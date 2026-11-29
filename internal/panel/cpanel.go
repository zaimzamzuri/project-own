package panel

// Moving an account in from cPanel: upload its backup, look at what's in
// it, choose what to bring over, and import it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/cpanel"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/ols"
	"github.com/projectownhq/own/internal/pkgs"
	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/internal/validate"
)

// maxImport is the largest backup accepted (50 GB).
const maxImport = 50 << 30

// imports keeps each upload's inspection between looking and importing.
var (
	importsMu sync.Mutex
	imports   = map[string]*helper.Inspection{}
)

// uploadCPanel saves an uploaded account backup. It's streamed to disk, so
// it can be gigabytes, and it may take longer than the panel's usual time
// limit for a request.
func (s *Server) uploadCPanel(w http.ResponseWriter, r *http.Request) {
	p, err := s.authenticate(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !p.isOwner() {
		writeErr(w, errNotAllowed)
		return
	}
	if r.ContentLength <= 0 {
		writeErr(w, errf(http.StatusLengthRequired, "send the backup's size with it"))
		return
	}
	if r.ContentLength > maxImport {
		writeErr(w, errf(http.StatusRequestEntityTooLarge, "backups up to 50 GB can be imported this way"))
		return
	}
	// The backup, its unpacked copy and the new sites: about three times
	// its size, and a gigabyte to spare.
	si := s.sysInfo(r.Context())
	needMB := int(3*r.ContentLength>>20) + 1024
	if si.DiskTotalMB > 0 && si.DiskFreeMB < needMB {
		writeErr(w, errf(http.StatusInsufficientStorage, fmt.Sprintf("importing this backup needs about %s of free disk; this server has %s", mb(needMB), mb(si.DiskFreeMB))))
		return
	}
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(6 * time.Hour))
	rc.SetWriteDeadline(time.Now().Add(6 * time.Hour))
	dir := filepath.Join(s.cfg.DataDir, "uploads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		writeErr(w, err)
		return
	}
	id := auth.RandomID()
	path := filepath.Join(dir, id+".tar.gz")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		writeErr(w, err)
		return
	}
	n, err := io.Copy(f, http.MaxBytesReader(w, r.Body, r.ContentLength))
	f.Close()
	if err != nil || n != r.ContentLength {
		os.Remove(path)
		writeErr(w, errf(http.StatusBadRequest, "the upload stopped before the end; try again"))
		return
	}
	s.audited(r, p, "import.upload", fmt.Sprintf("cPanel backup, %s", mb(int(n>>20))), nil)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "bytes": n})
}

// inspectCPanel unpacks the backup and says what's in it, and what of that
// would clash with what's already here.
func (s *Server) inspectCPanel(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	id := r.PathValue("id")
	if err := validate.ID(id); err != nil {
		return nil, errNotFound
	}
	j := s.startJob("Look inside the cPanel backup", p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		resp, err := s.call(ctx, j, "cpanel.inspect", map[string]string{"id": id})
		if err != nil {
			return nil, err
		}
		var ins helper.Inspection
		json.Unmarshal(resp.Result, &ins)
		importsMu.Lock()
		imports[id] = &ins
		importsMu.Unlock()
		return s.importPlan(ctx, &ins), nil
	})
	return map[string]string{"job": j.ID}, nil
}

// importPlan is the inspection with what clashes and which PHP each site
// would get.
func (s *Server) importPlan(ctx context.Context, ins *helper.Inspection) map[string]any {
	type domainView struct {
		cpanel.Domain
		PHP   string `json:"php"`   // the version it would get here
		Clash string `json:"clash"` // why it can't be imported, if it can't
	}
	var domains []domainView
	clashDB := map[string]bool{}
	s.store.View(func(st *store.State) {
		for _, d := range ins.Account.Domains {
			v := domainView{Domain: d, PHP: phpFor(d.PHPVersion)}
			for _, name := range append([]string{d.Name}, d.Aliases...) {
				if x := st.SiteByDomain(name); x != nil {
					v.Clash = name + " is already a site here"
				}
			}
			domains = append(domains, v)
		}
		for _, db := range ins.Account.Databases {
			clashDB[db] = st.DatabaseByName(db) != nil
		}
	})
	return map[string]any{"account": ins.Account, "domains": domains, "dbSites": ins.DBSites, "dbClash": clashDB,
		"mailInstalled": s.mailInstalled(ctx)}
}

// phpFor picks the PHP version for an imported site: the one it had, if
// Project OWN offers it, or the default (older sites may need a look).
func phpFor(v string) string {
	if slices.Contains(pkgs.PHPVersions, v) {
		return v
	}
	return pkgs.DefaultPHP
}

// runCPanelImport brings over the chosen domains and databases.
func (s *Server) runCPanelImport(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	id := r.PathValue("id")
	importsMu.Lock()
	ins := imports[id]
	importsMu.Unlock()
	if ins == nil {
		return nil, errf(http.StatusConflict, "look inside the backup first")
	}
	var a struct {
		Domains   []string `json:"domains"`
		Databases []string `json:"databases"`
		Mail      bool     `json:"mail"` // bring the imported domains' email over
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	var doms []cpanel.Domain
	for _, d := range ins.Account.Domains {
		if slices.Contains(a.Domains, d.Name) {
			doms = append(doms, d)
		}
	}
	var dbs []string
	for _, db := range ins.Account.Databases {
		if slices.Contains(a.Databases, db) {
			dbs = append(dbs, db)
		}
	}
	if len(doms)+len(dbs) == 0 {
		return nil, errf(http.StatusBadRequest, "choose at least one domain or database")
	}
	j := s.startJob("Import from cPanel", p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		return s.importCPanel(ctx, j, r, p, id, ins, doms, dbs, a.Mail)
	})
	return map[string]string{"job": j.ID}, nil
}

func (s *Server) importCPanel(ctx context.Context, j *Job, r *http.Request, p *principal, id string, ins *helper.Inspection, doms []cpanel.Domain, dbs []string, withMail bool) (any, error) {
	// What the sites and databases need, installed first.
	si := s.sysInfo(ctx)
	var need []string
	if !si.Packages["openlitespeed"] {
		need = append(need, "openlitespeed")
	}
	for _, d := range doms {
		v := "php" + phpFor(d.PHPVersion)
		if !si.Packages[v] && !si.Partial[v] && !slices.Contains(need, v) {
			need = append(need, v)
		}
	}
	if len(dbs) > 0 && !si.Packages["mariadb"] {
		need = append(need, "mariadb")
	}
	if len(need) > 0 {
		j.logf("Installing what the account needs: %s", titles(need))
		if _, err := s.call(ctx, j, "pkg.install", map[string]any{"names": need}); err != nil {
			return nil, err
		}
		s.refreshFirewall(ctx, j)
	}
	type siteResult struct {
		Domain string `json:"domain"`
		SiteID string `json:"siteId,omitempty"`
		OK     bool   `json:"ok"`
		Error  string `json:"error,omitempty"`
		PHP    string `json:"php,omitempty"`
	}
	type dbResult struct {
		Name  string                `json:"name"`
		OK    bool                  `json:"ok"`
		Error string                `json:"error,omitempty"`
		Users []helper.ImportedUser `json:"users,omitempty"`
	}
	var sites []siteResult
	siteFor := map[string]string{} // domain -> new site ID
	failed := 0
	for _, d := range doms {
		j.logf("— %s", d.Name)
		res := siteResult{Domain: d.Name, PHP: phpFor(d.PHPVersion)}
		site, err := s.importSite(ctx, j, id, d)
		if err == nil {
			res.OK, res.SiteID = true, site.ID
			siteFor[d.Name] = site.ID
		} else {
			failed++
			res.Error = err.Error()
			j.logf("%s wasn't imported: %v", d.Name, err)
		}
		s.audited(r, p, "import.site", d.Name, err)
		sites = append(sites, res)
	}
	var dbResults []dbResult
	for _, db := range dbs {
		j.logf("— database %s", db)
		var users []cpanel.DBUser
		for _, u := range ins.Account.DBUsers {
			if slices.Contains(u.Databases, db) {
				users = append(users, u)
			}
		}
		res := dbResult{Name: db}
		resp, err := s.call(ctx, j, "cpanel.db", map[string]any{"id": id, "db": db, "users": users})
		if err == nil {
			json.Unmarshal(resp.Result, &res.Users)
			res.OK = true
			// The site whose wp-config.php names it, or the account's main domain.
			owner := siteFor[ins.DBSites[db]]
			if owner == "" {
				owner = siteFor[ins.Account.MainDomain]
			}
			user := db
			if len(users) > 0 {
				user = users[0].Name
			}
			s.store.Update(func(st *store.State) error {
				st.Databases = append(st.Databases, &store.Database{ID: auth.RandomID(), Name: db, User: user, SiteID: owner, Engine: "mariadb", CreatedAt: time.Now().UTC()})
				return nil
			})
		} else {
			failed++
			res.Error = err.Error()
			j.logf("Database %s wasn't imported: %v", db, err)
		}
		s.audited(r, p, "import.database", db, err)
		dbResults = append(dbResults, res)
	}
	var mailResults []importedMailbox
	if withMail && len(ins.Account.MailAccounts)+len(ins.Account.Forwards) > 0 {
		if s.mailInstalled(ctx) {
			var n int
			mailResults, n = s.importMail(ctx, j, r, p, id, ins, siteFor)
			failed += n
		} else {
			j.logf("Email isn't installed here, so the email accounts weren't brought over")
		}
	}
	s.refreshSecurity(ctx, j)
	s.call(ctx, j, "cpanel.cleanup", map[string]string{"id": id})
	importsMu.Lock()
	delete(imports, id)
	importsMu.Unlock()
	var err error
	if failed > 0 {
		err = fmt.Errorf("%s couldn't be imported; see above", plural(failed, "item", "items"))
	}
	return map[string]any{"sites": sites, "databases": dbResults, "mailboxes": ins.Account.Mailboxes, "mail": mailResults}, err
}

type importedMailbox struct {
	Address  string `json:"address"`
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
	Password string `json:"password,omitempty"` // a new one, when the old one couldn't come over
}

// importMail brings the email of the imported domains over: email is turned
// on for each, its accounts come with their password hashes (or a new
// password, shown once), its forwarders too, then each mailbox's mail.
func (s *Server) importMail(ctx context.Context, j *Job, r *http.Request, p *principal, id string, ins *helper.Inspection, siteFor map[string]string) ([]importedMailbox, int) {
	domainOf := func(addr string) string { _, d, _ := strings.Cut(addr, "@"); return d }
	want := map[string]bool{}
	for _, a := range ins.Account.MailAccounts {
		want[domainOf(a.Address)] = siteFor[domainOf(a.Address)] != ""
	}
	for _, f := range ins.Account.Forwards {
		want[domainOf(f.Address)] = siteFor[domainOf(f.Address)] != ""
	}
	now := time.Now().UTC()
	var doms []*store.MailDomain
	for d, ok := range want {
		if !ok {
			continue
		}
		resp, err := s.call(ctx, j, "mail.dkim", map[string]string{"domain": d})
		if err != nil {
			j.logf("Email for %s wasn't turned on: %v", d, err)
			want[d] = false
			continue
		}
		var k map[string]string
		json.Unmarshal(resp.Result, &k)
		doms = append(doms, &store.MailDomain{Domain: d, SiteID: siteFor[d], DKIM: k["key"], CreatedAt: now})
	}
	// The hashes come from the backup itself, never from the request.
	hashes := map[string]string{}
	if resp, err := s.call(ctx, j, "cpanel.mailhashes", map[string]string{"id": id}); err == nil {
		json.Unmarshal(resp.Result, &hashes)
	}
	var results []importedMailbox
	var boxes []*store.Mailbox
	for _, a := range ins.Account.MailAccounts {
		if !want[domainOf(a.Address)] {
			continue
		}
		res := importedMailbox{Address: a.Address}
		hash := hashes[a.Address]
		if hash == "" {
			res.Password = auth.RandomString(20)
			hash, _ = hashMailPassword(res.Password)
		}
		boxes = append(boxes, &store.Mailbox{Address: a.Address, Domain: domainOf(a.Address), Hash: hash, QuotaMB: a.QuotaMB, CreatedAt: now})
		results = append(results, res)
	}
	var aliases []*store.MailAlias
	for _, f := range ins.Account.Forwards {
		if want[domainOf(f.Address)] {
			aliases = append(aliases, &store.MailAlias{Address: f.Address, Domain: domainOf(f.Address), To: f.To, CreatedAt: now})
		}
	}
	if len(doms) == 0 {
		return results, 0
	}
	added := map[string]bool{}
	err := s.changeMail(ctx, func(st *store.State) error {
		for _, d := range doms {
			if st.MailDomainByName(d.Domain) == nil {
				st.MailDomains = append(st.MailDomains, d)
			}
		}
		for _, b := range boxes {
			if st.MailboxByAddress(b.Address) == nil && st.MailAliasByAddress(b.Address) == nil {
				st.Mailboxes = append(st.Mailboxes, b)
				added[b.Address] = true
			}
		}
		for _, al := range aliases {
			if st.MailboxByAddress(al.Address) == nil && st.MailAliasByAddress(al.Address) == nil {
				st.MailAliases = append(st.MailAliases, al)
			}
		}
		return nil
	}, func(st *store.State) {
		for _, d := range doms {
			st.MailDomains = removeMailDomain(st.MailDomains, d.Domain)
		}
		for addr := range added {
			st.Mailboxes = removeMailbox(st.Mailboxes, addr)
		}
		for _, al := range aliases {
			st.MailAliases = removeMailAlias(st.MailAliases, al.Address)
		}
	})
	failed := 0
	for i := range results {
		res := &results[i]
		switch {
		case err != nil:
			res.Error = err.Error()
		case !added[res.Address]:
			res.Error = "it's already here"
		default:
			_, cerr := s.call(ctx, j, "cpanel.mail", map[string]string{"id": id, "address": res.Address})
			res.OK = cerr == nil
			if cerr != nil {
				res.Error = "made, but its mail wasn't copied: " + cerr.Error()
			}
		}
		if !res.OK {
			failed++
			res.Password = "" // it wasn't made with it
		}
		s.audited(r, p, "import.mailbox", res.Address, errorFrom(res.Error))
	}
	j.logf("Email: %s and %s brought over", plural(len(added), "mailbox", "mailboxes"), plural(len(aliases), "forward", "forwards"))
	return results, failed
}

func errorFrom(msg string) error {
	if msg == "" {
		return nil
	}
	return errors.New(msg)
}

// importSite sets a site up for an imported domain and copies its files in.
func (s *Server) importSite(ctx context.Context, j *Job, importID string, d cpanel.Domain) (*store.Site, error) {
	var clash string
	s.store.View(func(st *store.State) {
		for _, name := range append([]string{d.Name}, d.Aliases...) {
			if x := st.SiteByDomain(name); x != nil {
				clash = name + " is already a site here"
			}
		}
	})
	if clash != "" {
		return nil, fmt.Errorf("%s", clash)
	}
	id := auth.RandomID()
	site := &store.Site{ID: id, Domain: d.Name, Aliases: d.Aliases, Kind: "php", PHPVersion: phpFor(d.PHPVersion),
		SysUser: ols.SysUser(id), Root: ols.Site{Domain: d.Name}.Root(), SSL: "selfsigned", CreatedAt: time.Now().UTC()}
	if _, err := s.call(ctx, j, "site.prepare", toOLS(site)); err != nil {
		return nil, err
	}
	if _, err := s.call(ctx, j, "ols.apply", s.olsConfig(append(s.liveSites(), site))); err != nil {
		s.call(ctx, j, "site.purge", map[string]string{"id": site.ID})
		return nil, err
	}
	s.store.Update(func(st *store.State) error {
		st.Sites = append(st.Sites, site)
		st.Plans = append(st.Plans, &store.BackupPlan{SiteID: site.ID, Schedule: "daily", KeepLast: 14})
		return nil
	})
	if _, err := s.call(ctx, j, "cpanel.files", map[string]any{"id": importID, "docRoot": d.DocRoot, "site": toOLS(site)}); err != nil {
		return site, fmt.Errorf("the site is set up, but its files couldn't be copied: %w", err)
	}
	return site, nil
}

// cancelCPanel throws an upload away.
func (s *Server) cancelCPanel(r *http.Request, p *principal) (any, error) {
	if !p.isOwner() {
		return nil, errNotAllowed
	}
	id := r.PathValue("id")
	if err := validate.ID(id); err != nil {
		return nil, errNotFound
	}
	importsMu.Lock()
	delete(imports, id)
	importsMu.Unlock()
	os.Remove(filepath.Join(s.cfg.DataDir, "uploads", id+".tar.gz"))
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	_, err := s.call(ctx, nil, "cpanel.cleanup", map[string]string{"id": id})
	return nil, err
}
