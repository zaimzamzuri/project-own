package panel

// Email: domains, mailboxes and forwards. The panel keeps them (passwords
// only as hashes) and the helper writes the mail servers' settings from the
// whole list each time, under one lock, so they always match.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/mail"
	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/internal/validate"
)

var mailMu sync.Mutex // one change to the mail servers at a time

// mailHost is the name the server gives when it sends: the owner's choice,
// or the first domain that got email.
func mailHost(st *store.State) string {
	if st.Settings.MailHost != "" {
		return st.Settings.MailHost
	}
	doms := append([]*store.MailDomain(nil), st.MailDomains...)
	sort.Slice(doms, func(i, j int) bool { return doms[i].CreatedAt.Before(doms[j].CreatedAt) })
	if len(doms) > 0 {
		return doms[0].Domain
	}
	return "localhost.localdomain"
}

func mailConfig(st *store.State) mail.Config {
	c := mail.Config{Hostname: mailHost(st)}
	for _, d := range st.MailDomains {
		c.Domains = append(c.Domains, mail.Domain{Name: d.Domain})
	}
	for _, m := range st.Mailboxes {
		c.Mailboxes = append(c.Mailboxes, mail.Mailbox{Address: m.Address, Hash: m.Hash, QuotaMB: m.QuotaMB})
	}
	for _, a := range st.MailAliases {
		c.Aliases = append(c.Aliases, mail.Alias{Address: a.Address, To: append([]string(nil), a.To...)})
	}
	return c
}

// applyMail writes the mail servers' settings from the panel's state.
func (s *Server) applyMail(ctx context.Context, j *Job) error {
	return s.applyMailWith(ctx, j, nil)
}

// applyMailWith is applyMail with a last change to the settings.
func (s *Server) applyMailWith(ctx context.Context, j *Job, edit func(*mail.Config)) error {
	var c mail.Config
	s.store.View(func(st *store.State) { c = mailConfig(st) })
	if edit != nil {
		edit(&c)
	}
	_, err := s.call(ctx, j, "mail.apply", c)
	return err
}

// refreshMail rewrites the mail settings if there's any email, such as after
// a certificate changed, so mail apps get it too.
func (s *Server) refreshMail(ctx context.Context, j *Job) {
	n := 0
	s.store.View(func(st *store.State) { n = len(st.MailDomains) })
	if n == 0 {
		return
	}
	mailMu.Lock()
	defer mailMu.Unlock()
	if err := s.applyMail(ctx, j); err != nil && j != nil {
		j.logf("Email settings not updated: %v", err)
	}
}

// changeMail makes a change to the state, applies it, and undoes the state
// change if the mail servers refuse it.
func (s *Server) changeMail(ctx context.Context, change func(st *store.State) error, undo func(st *store.State)) error {
	mailMu.Lock()
	defer mailMu.Unlock()
	if err := s.store.Update(change); err != nil {
		return err
	}
	if err := s.applyMail(ctx, nil); err != nil {
		s.store.Update(func(st *store.State) error { undo(st); return nil })
		s.applyMail(ctx, nil)
		return err
	}
	return nil
}

func (s *Server) mailInstalled(ctx context.Context) bool { return s.sysInfo(ctx).Packages["mail"] }

func hashMailPassword(pw string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), 10)
	if err != nil {
		return "", err
	}
	return "{BLF-CRYPT}" + string(h), nil
}

// mailDomainFor finds a mail domain and checks the caller's access to its site.
func (s *Server) mailDomainFor(p *principal, domain string, need store.Level) (*store.MailDomain, error) {
	var d *store.MailDomain
	s.store.View(func(st *store.State) {
		if x := st.MailDomainByName(strings.ToLower(domain)); x != nil {
			c := *x
			d = &c
		}
	})
	if d == nil || !p.can(d.SiteID, store.LevelView) {
		return nil, errNotFound
	}
	if !p.can(d.SiteID, need) {
		return nil, errNotAllowed
	}
	return d, nil
}

type mailboxView struct {
	Address   string    `json:"address"`
	QuotaMB   int       `json:"quotaMb,omitempty"`
	UsedMB    int       `json:"usedMb"`
	CreatedAt time.Time `json:"createdAt"`
}

type mailDomainView struct {
	Domain    string             `json:"domain"`
	SiteID    string             `json:"siteId"`
	Manage    bool               `json:"manage"`
	Mailboxes []mailboxView      `json:"mailboxes"`
	Aliases   []*store.MailAlias `json:"aliases"`
	Records   []mail.DNSRecord   `json:"records"`
}

func (s *Server) getMail(r *http.Request, p *principal) (any, error) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	si := s.sysInfo(ctx)
	installed := si.Packages["mail"]
	usage := map[string]helper.MailboxUsage{}
	if installed {
		if resp, err := s.call(ctx, nil, "mail.usage", nil); err == nil {
			json.Unmarshal(resp.Result, &usage)
		}
	}
	out := map[string]any{"installed": installed, "spam": installed && si.Packages["spam"]}
	if installed && si.Packages["spam"] {
		var learned helper.SpamLearned
		if resp, err := s.call(ctx, nil, "spam.learned", nil); err == nil && json.Unmarshal(resp.Result, &learned) == nil {
			out["learned"] = learned
		}
	}
	var doms []mailDomainView
	s.store.View(func(st *store.State) {
		out["host"] = mailHost(st)
		for _, a := range st.Apps {
			if a.Name == "roundcube" {
				if site := st.SiteByID(a.SiteID); site != nil {
					out["webmail"] = validate.SiteURL(site.Domain)
				}
			}
		}
		for _, d := range st.MailDomains {
			if !p.can(d.SiteID, store.LevelView) {
				continue
			}
			v := mailDomainView{Domain: d.Domain, SiteID: d.SiteID, Manage: p.can(d.SiteID, store.LevelManage),
				Mailboxes: []mailboxView{}, Aliases: []*store.MailAlias{}, Records: mail.Records(d.Domain, d.DKIM, "")}
			for _, m := range st.Mailboxes {
				if m.Domain == d.Domain {
					v.Mailboxes = append(v.Mailboxes, mailboxView{Address: m.Address, QuotaMB: m.QuotaMB, UsedMB: usage[m.Address].UsedMB, CreatedAt: m.CreatedAt})
				}
			}
			for _, a := range st.MailAliases {
				if a.Domain == d.Domain {
					c := *a
					v.Aliases = append(v.Aliases, &c)
				}
			}
			doms = append(doms, v)
		}
	})
	sort.Slice(doms, func(i, j int) bool { return doms[i].Domain < doms[j].Domain })
	if doms == nil {
		doms = []mailDomainView{}
	}
	out["domains"] = doms
	return out, nil
}

func (s *Server) setMailSettings(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	var a struct {
		Host string `json:"host"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	host := strings.ToLower(strings.TrimSpace(a.Host))
	if host != "" {
		if err := validate.Domain(host); err != nil {
			return nil, errf(http.StatusBadRequest, "the mail server name must be a full domain name, such as mail.example.com")
		}
	}
	var before string
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	err := s.changeMail(ctx, func(st *store.State) error {
		before = st.Settings.MailHost
		st.Settings.MailHost = host
		return nil
	}, func(st *store.State) { st.Settings.MailHost = before })
	s.audited(r, p, "mail.settings", host, err)
	return nil, err
}

// enableMail turns email on for a site's domain.
func (s *Server) enableMail(r *http.Request, p *principal) (any, error) {
	var a struct {
		SiteID string `json:"siteId"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	var site *store.Site
	s.store.View(func(st *store.State) {
		if x := st.SiteByID(a.SiteID); x != nil && x.DeletedAt == nil {
			c := *x
			site = &c
		}
	})
	if site == nil || !p.can(site.ID, store.LevelView) {
		return nil, errNotFound
	}
	if !p.can(site.ID, store.LevelManage) {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	if !s.mailInstalled(ctx) {
		return nil, errf(http.StatusConflict, mail.ErrNoMail.Error())
	}
	exists := false
	s.store.View(func(st *store.State) { exists = st.MailDomainByName(site.Domain) != nil })
	if exists {
		return nil, errf(http.StatusConflict, site.Domain+" already has email")
	}
	resp, err := s.call(ctx, nil, "mail.dkim", map[string]string{"domain": site.Domain})
	if err != nil {
		return nil, err
	}
	var k map[string]string
	json.Unmarshal(resp.Result, &k)
	d := &store.MailDomain{Domain: site.Domain, SiteID: site.ID, DKIM: k["key"], CreatedAt: time.Now().UTC()}
	err = s.changeMail(ctx, func(st *store.State) error {
		if st.MailDomainByName(d.Domain) != nil {
			return errf(http.StatusConflict, d.Domain+" already has email")
		}
		st.MailDomains = append(st.MailDomains, d)
		return nil
	}, func(st *store.State) { st.MailDomains = removeMailDomain(st.MailDomains, d.Domain) })
	s.audited(r, p, "mail.domain.enable", d.Domain, err)
	if err != nil {
		return nil, err
	}
	return map[string]any{"domain": d.Domain, "records": mail.Records(d.Domain, d.DKIM, "")}, nil
}

func removeMailDomain(list []*store.MailDomain, domain string) []*store.MailDomain {
	var out []*store.MailDomain
	for _, x := range list {
		if x.Domain != domain {
			out = append(out, x)
		}
	}
	return out
}

// disableMail turns email off for a domain: its mailboxes and forwards go.
// Its mail is kept on disk (and in backups) unless deleteMail=1.
func (s *Server) disableMail(r *http.Request, p *principal) (any, error) {
	d, err := s.mailDomainFor(p, r.PathValue("domain"), store.LevelManage)
	if err != nil {
		return nil, err
	}
	deleteMail := r.URL.Query().Get("deleteMail") == "1"
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	var saved store.State
	err = s.changeMail(ctx, func(st *store.State) error {
		saved.MailDomains, saved.Mailboxes, saved.MailAliases = st.MailDomains, st.Mailboxes, st.MailAliases
		st.MailDomains = removeMailDomain(st.MailDomains, d.Domain)
		var mbs []*store.Mailbox
		for _, m := range st.Mailboxes {
			if m.Domain != d.Domain {
				mbs = append(mbs, m)
			}
		}
		var als []*store.MailAlias
		for _, a := range st.MailAliases {
			if a.Domain != d.Domain {
				als = append(als, a)
			}
		}
		st.Mailboxes, st.MailAliases = mbs, als
		return nil
	}, func(st *store.State) {
		st.MailDomains, st.Mailboxes, st.MailAliases = saved.MailDomains, saved.Mailboxes, saved.MailAliases
	})
	if err == nil {
		_, err = s.call(ctx, nil, "mail.forget", map[string]any{"domain": d.Domain, "deleteMail": deleteMail})
	}
	what := d.Domain
	if deleteMail {
		what += " (mail deleted)"
	}
	s.audited(r, p, "mail.domain.disable", what, err)
	return nil, err
}

// addMailbox makes an email account. Without a password, one is made and
// shown once.
func (s *Server) addMailbox(r *http.Request, p *principal) (any, error) {
	var a struct {
		Address  string `json:"address"`
		Password string `json:"password"`
		QuotaMB  int    `json:"quotaMb"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	addr, err := mail.Address(a.Address)
	if err != nil {
		return nil, errf(http.StatusBadRequest, err.Error())
	}
	_, domain, _ := strings.Cut(addr, "@")
	if _, err := s.mailDomainFor(p, domain, store.LevelManage); err != nil {
		return nil, err
	}
	if a.QuotaMB < 0 || a.QuotaMB > 1<<20 {
		return nil, errf(http.StatusBadRequest, "the size limit must be between 0 (none) and 1 TB")
	}
	pw, made := a.Password, false
	if pw == "" {
		pw, made = auth.RandomString(20), true
	} else if err := validate.Password(pw); err != nil {
		return nil, errf(http.StatusBadRequest, err.Error())
	}
	hash, err := hashMailPassword(pw)
	if err != nil {
		return nil, err
	}
	m := &store.Mailbox{Address: addr, Domain: domain, Hash: hash, QuotaMB: a.QuotaMB, CreatedAt: time.Now().UTC()}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	err = s.changeMail(ctx, func(st *store.State) error {
		if st.MailboxByAddress(addr) != nil || st.MailAliasByAddress(addr) != nil {
			return errf(http.StatusConflict, addr+" already exists")
		}
		st.Mailboxes = append(st.Mailboxes, m)
		return nil
	}, func(st *store.State) { st.Mailboxes = removeMailbox(st.Mailboxes, addr) })
	s.audited(r, p, "mail.mailbox.add", addr, err)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"address": addr}
	if made {
		out["password"] = pw
	}
	return out, nil
}

func removeMailbox(list []*store.Mailbox, addr string) []*store.Mailbox {
	var out []*store.Mailbox
	for _, x := range list {
		if x.Address != addr {
			out = append(out, x)
		}
	}
	return out
}

// mailboxFor finds a mailbox and checks the caller manages its domain.
func (s *Server) mailboxFor(r *http.Request, p *principal) (*store.Mailbox, error) {
	addr, err := mail.Address(r.PathValue("address"))
	if err != nil {
		return nil, errNotFound
	}
	_, domain, _ := strings.Cut(addr, "@")
	if _, err := s.mailDomainFor(p, domain, store.LevelManage); err != nil {
		return nil, err
	}
	var m *store.Mailbox
	s.store.View(func(st *store.State) {
		if x := st.MailboxByAddress(addr); x != nil {
			c := *x
			m = &c
		}
	})
	if m == nil {
		return nil, errNotFound
	}
	return m, nil
}

// changeMailbox sets a new password (a made one if newPassword is true) or
// a new size limit.
func (s *Server) changeMailbox(r *http.Request, p *principal) (any, error) {
	m, err := s.mailboxFor(r, p)
	if err != nil {
		return nil, err
	}
	var a struct {
		Password    string `json:"password"`
		NewPassword bool   `json:"newPassword"`
		QuotaMB     *int   `json:"quotaMb"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	out := map[string]any{"address": m.Address}
	hash := m.Hash
	if a.NewPassword || a.Password != "" {
		pw := a.Password
		if a.NewPassword {
			pw = auth.RandomString(20)
			out["password"] = pw
		} else if err := validate.Password(pw); err != nil {
			return nil, errf(http.StatusBadRequest, err.Error())
		}
		if hash, err = hashMailPassword(pw); err != nil {
			return nil, err
		}
	}
	quota := m.QuotaMB
	if a.QuotaMB != nil {
		if *a.QuotaMB < 0 || *a.QuotaMB > 1<<20 {
			return nil, errf(http.StatusBadRequest, "the size limit must be between 0 (none) and 1 TB")
		}
		quota = *a.QuotaMB
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	err = s.changeMail(ctx, func(st *store.State) error {
		x := st.MailboxByAddress(m.Address)
		if x == nil {
			return errNotFound
		}
		x.Hash, x.QuotaMB = hash, quota
		return nil
	}, func(st *store.State) {
		if x := st.MailboxByAddress(m.Address); x != nil {
			x.Hash, x.QuotaMB = m.Hash, m.QuotaMB
		}
	})
	what := m.Address
	if hash != m.Hash {
		what += ": new password"
	}
	if quota != m.QuotaMB {
		what += fmt.Sprintf(": size limit %d MB", quota)
	}
	s.audited(r, p, "mail.mailbox.change", what, err)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) deleteMailbox(r *http.Request, p *principal) (any, error) {
	m, err := s.mailboxFor(r, p)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	err = s.changeMail(ctx, func(st *store.State) error {
		st.Mailboxes = removeMailbox(st.Mailboxes, m.Address)
		return nil
	}, func(st *store.State) { st.Mailboxes = append(st.Mailboxes, m) })
	if err == nil {
		_, err = s.call(ctx, nil, "mail.mailbox.delete", map[string]string{"address": m.Address})
	}
	s.audited(r, p, "mail.mailbox.delete", m.Address, err)
	return nil, err
}

func (s *Server) addMailAlias(r *http.Request, p *principal) (any, error) {
	var a struct {
		Address string   `json:"address"`
		To      []string `json:"to"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	addr, err := mail.Address(a.Address)
	if err != nil {
		return nil, errf(http.StatusBadRequest, err.Error())
	}
	_, domain, _ := strings.Cut(addr, "@")
	if _, err := s.mailDomainFor(p, domain, store.LevelManage); err != nil {
		return nil, err
	}
	var to []string
	for _, t := range a.To {
		if strings.TrimSpace(t) == "" {
			continue
		}
		x, err := mail.Address(t)
		if err != nil {
			return nil, errf(http.StatusBadRequest, err.Error())
		}
		if x == addr {
			return nil, errf(http.StatusBadRequest, "an address can't forward to itself")
		}
		to = append(to, x)
	}
	if len(to) == 0 || len(to) > 20 {
		return nil, errf(http.StatusBadRequest, "forward it to between 1 and 20 addresses")
	}
	al := &store.MailAlias{Address: addr, Domain: domain, To: to, CreatedAt: time.Now().UTC()}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	err = s.changeMail(ctx, func(st *store.State) error {
		if st.MailboxByAddress(addr) != nil || st.MailAliasByAddress(addr) != nil {
			return errf(http.StatusConflict, addr+" already exists")
		}
		st.MailAliases = append(st.MailAliases, al)
		return nil
	}, func(st *store.State) { st.MailAliases = removeMailAlias(st.MailAliases, addr) })
	s.audited(r, p, "mail.alias.add", addr+" → "+strings.Join(to, ", "), err)
	return nil, err
}

func removeMailAlias(list []*store.MailAlias, addr string) []*store.MailAlias {
	var out []*store.MailAlias
	for _, x := range list {
		if x.Address != addr {
			out = append(out, x)
		}
	}
	return out
}

func (s *Server) deleteMailAlias(r *http.Request, p *principal) (any, error) {
	addr, err := mail.Address(r.PathValue("address"))
	if err != nil {
		return nil, errNotFound
	}
	_, domain, _ := strings.Cut(addr, "@")
	if _, err := s.mailDomainFor(p, domain, store.LevelManage); err != nil {
		return nil, err
	}
	var al *store.MailAlias
	s.store.View(func(st *store.State) {
		if x := st.MailAliasByAddress(addr); x != nil {
			c := *x
			al = &c
		}
	})
	if al == nil {
		return nil, errNotFound
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	err = s.changeMail(ctx, func(st *store.State) error {
		st.MailAliases = removeMailAlias(st.MailAliases, addr)
		return nil
	}, func(st *store.State) { st.MailAliases = append(st.MailAliases, al) })
	s.audited(r, p, "mail.alias.delete", addr, err)
	return nil, err
}

// DNSCheck is how one of a mail domain's DNS records looks from outside.
type DNSCheck struct {
	mail.DNSRecord
	Status string `json:"status"` // ok, missing, different
	Found  string `json:"found,omitempty"`
}

// checkMailDNS looks up the records a mail domain needs.
func (s *Server) checkMailDNS(r *http.Request, p *principal) (any, error) {
	d, err := s.mailDomainFor(p, r.PathValue("domain"), store.LevelView)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	return mailDNS(ctx, d), nil
}

// mailDNS compares a mail domain's DNS records with the ones it needs.
func mailDNS(ctx context.Context, d *store.MailDomain) []DNSCheck {
	res := &net.Resolver{}
	txt := func(name, prefix string) string {
		recs, _ := res.LookupTXT(ctx, name)
		for _, t := range recs {
			if strings.HasPrefix(strings.ToLower(t), strings.ToLower(prefix)) {
				return t
			}
		}
		return ""
	}
	var out []DNSCheck
	for _, rec := range mail.Records(d.Domain, d.DKIM, "") {
		c := DNSCheck{DNSRecord: rec, Status: "missing"}
		switch {
		case rec.Type == "MX":
			mxs, _ := res.LookupMX(ctx, d.Domain)
			var found []string
			for _, mx := range mxs {
				host := strings.TrimSuffix(strings.ToLower(mx.Host), ".")
				found = append(found, host)
				if host == d.Domain {
					c.Status = "ok"
				}
			}
			if c.Status != "ok" && len(found) > 0 {
				c.Status, c.Found = "different", strings.Join(found, ", ")
			}
		case strings.HasPrefix(rec.Value, "v=spf1"):
			if t := txt(rec.Name, "v=spf1"); t != "" {
				c.Status, c.Found = "ok", t
				if !strings.Contains(t, " a") && !strings.Contains(t, " mx") && !strings.Contains(t, "ip4:") {
					c.Status = "different"
				}
			}
		case strings.HasPrefix(rec.Value, "v=DKIM1"):
			if t := txt(rec.Name, "v=DKIM1"); t != "" {
				c.Status, c.Found = "different", t
				if strings.Contains(strings.ReplaceAll(t, " ", ""), "p="+d.DKIM) {
					c.Status, c.Found = "ok", ""
				}
			}
		case strings.HasPrefix(rec.Value, "v=DMARC1"):
			if t := txt(rec.Name, "v=DMARC1"); t != "" {
				c.Status, c.Found = "ok", t
			}
		}
		out = append(out, c)
	}
	return out
}

// mailLog shows the mail servers' log: all of it to admins, or the lines
// naming one domain to those who manage it.
func (s *Server) mailLog(r *http.Request, p *principal) (any, error) {
	domain := strings.ToLower(r.URL.Query().Get("domain"))
	if domain == "" {
		if !p.isAdmin() {
			return nil, errNotAllowed
		}
	} else if _, err := s.mailDomainFor(p, domain, store.LevelManage); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	resp, err := s.call(ctx, nil, "mail.log", map[string]any{"domain": domain, "lines": 300})
	if err != nil {
		return nil, err
	}
	return resp.Result, nil
}
