// Package store keeps the panel's own state: users, tokens, sites, databases
// and settings. It is one JSON file written atomically (write, fsync, rename),
// readable only by the panel. Config files on the server are generated from it.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/apps"
	"github.com/projectownhq/own/internal/balancer"
	"github.com/projectownhq/own/internal/ols"
)

type Role string

const (
	RoleOwner  Role = "owner"
	RoleAdmin  Role = "admin"
	RoleMember Role = "member"
)

// Level is what a member may do on one site.
type Level string

const (
	LevelManage Level = "manage"
	LevelDeploy Level = "deploy"
	LevelView   Level = "view"
)

// Rank orders levels so they can be compared: view < deploy < manage.
func (l Level) Rank() int {
	switch l {
	case LevelManage:
		return 3
	case LevelDeploy:
		return 2
	case LevelView:
		return 1
	}
	return 0
}

func (l Level) Valid() bool { return l.Rank() > 0 }
func (r Role) Valid() bool  { return r == RoleOwner || r == RoleAdmin || r == RoleMember }

type User struct {
	ID           string           `json:"id"`
	Username     string           `json:"username"`
	PasswordHash string           `json:"passwordHash"`
	TOTPSecret   string           `json:"totpSecret,omitempty"`
	TOTPEnabled  bool             `json:"totpEnabled"`
	LastTOTPStep int64            `json:"lastTotpStep,omitempty"`
	Role         Role             `json:"role"`
	Sites        map[string]Level `json:"sites,omitempty"` // members only
	Disabled     bool             `json:"disabled,omitempty"`
	CreatedAt    time.Time        `json:"createdAt"`
}

type Token struct {
	ID        string           `json:"id"`
	Name      string           `json:"name"`
	UserID    string           `json:"userId"`
	Hash      string           `json:"hash"`
	Sites     map[string]Level `json:"sites,omitempty"` // nil: the user's own access
	ExpiresAt *time.Time       `json:"expiresAt,omitempty"`
	AllowIPs  []string         `json:"allowIps,omitempty"`
	ReadOnly  bool             `json:"readOnly,omitempty"` // can look, can't change anything
	CreatedAt time.Time        `json:"createdAt"`
	LastUsed  *time.Time       `json:"lastUsed,omitempty"`
}

type Site struct {
	ID         string     `json:"id"`
	Domain     string     `json:"domain"`
	Aliases    []string   `json:"aliases,omitempty"`
	Kind       string     `json:"kind"` // php, static, or proxy (an app)
	ProxyPort  int        `json:"proxyPort,omitempty"`
	Start      string     `json:"start,omitempty"`     // apps: the command that starts the app
	Runtime    string     `json:"runtime,omitempty"`   // apps: the runtime version, such as node@22 ("" is the server's own package)
	Worker     bool       `json:"worker,omitempty"`    // apps: no website (a bot or worker)
	PHPApp     string     `json:"phpApp,omitempty"`    // a one-click PHP app installed on it, such as "WordPress 7.1.5"
	AppID      string     `json:"appId,omitempty"`     // the app this site belongs to
	StagingOf  string     `json:"stagingOf,omitempty"` // a staging copy: the live site's ID
	Tasks      []ols.Task `json:"tasks,omitempty"`     // its scheduled commands
	Limits     ols.Limits `json:"limits,omitzero"`     // its share of the server (CPU, memory, processes, PHP requests at once)
	Preview    string     `json:"preview,omitempty"`   // a name to try it at before its domain points here (plain HTTP)
	PHPVersion string     `json:"phpVersion,omitempty"`
	SysUser    string     `json:"sysUser"`
	Root       string     `json:"root"`
	SSL        string     `json:"ssl"` // none, selfsigned, letsencrypt
	CertNames  []string   `json:"certNames,omitempty"`
	CertUntil  *time.Time `json:"certUntil,omitempty"`
	CertErr    string     `json:"certErr,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
	DeletedAt  *time.Time `json:"deletedAt,omitempty"` // in the bin
	Trash      string     `json:"trash,omitempty"`     // where the files wait in the bin
	// A PHP site's tuning from its Optimize card: XML-RPC, keeping PHP
	// warm, PHP's memory limit and its app's background jobs.
	ols.Tune
	// A load balancer's backends, and the page its health checks ask for.
	Backends   []balancer.Backend `json:"backends,omitempty"`
	HealthPath string             `json:"healthPath,omitempty"`
}

type Database struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	User      string    `json:"user"`
	SiteID    string    `json:"siteId,omitempty"`
	Engine    string    `json:"engine"`           // mariadb or postgresql
	CopyOf    string    `json:"copyOf,omitempty"` // a staging copy's: the live database it was copied from
	CreatedAt time.Time `json:"createdAt"`
}

type BackupPlan struct {
	SiteID   string     `json:"siteId"`
	Schedule string     `json:"schedule"` // off, hourly, daily, weekly
	KeepLast int        `json:"keepLast"`
	LastRun  *time.Time `json:"lastRun,omitempty"`
	LastOK   *time.Time `json:"lastOk,omitempty"`
	LastErr  string     `json:"lastErr,omitempty"`
	// The last offsite copy of this site's backups, when offsite copies are on.
	LastOffsite *time.Time `json:"lastOffsite,omitempty"`
	OffsiteErr  string     `json:"offsiteErr,omitempty"`
}

// Offsite is where offsite copies of backups go. The secret key isn't
// here: only the helper keeps it, in a root-only file.
type Offsite struct {
	Kind        string    `json:"kind"` // s3 or sftp
	Endpoint    string    `json:"endpoint,omitempty"`
	Region      string    `json:"region,omitempty"`
	Bucket      string    `json:"bucket,omitempty"`
	AccessKey   string    `json:"accessKey,omitempty"`
	Host        string    `json:"host,omitempty"`
	Port        int       `json:"port,omitempty"`
	User        string    `json:"user,omitempty"`
	Path        string    `json:"path"`
	ConnectedAt time.Time `json:"connectedAt"`
	ConnectedBy string    `json:"connectedBy,omitempty"`
}

type Settings struct {
	SetupDone  bool     `json:"setupDone"`
	ServerName string   `json:"serverName"`
	Preset     string   `json:"preset,omitempty"`
	ExtraPorts []string `json:"extraPorts,omitempty"` // "25565/tcp"
	PanelFrom  []string `json:"panelFrom,omitempty"`  // empty: panel open to all
	PanelPort  int      `json:"panelPort,omitempty"`
	// AutoUpdateCheck asks GitHub once a day whether there's a newer
	// release. Off unless the owner turns it on: no phoning home.
	AutoUpdateCheck bool `json:"autoUpdateCheck,omitempty"`
	// WeeklySecurity runs the security check-up and malware scan (whichever
	// is installed) once a week, at night.
	WeeklySecurity bool      `json:"weeklySecurity,omitempty"`
	SecurityRunAt  time.Time `json:"securityRunAt,omitempty"` // the last weekly run
	// Offsite is where backups are copied, if anywhere.
	Offsite *Offsite `json:"offsite,omitempty"`
	// KitAt is when an owner last downloaded the recovery kit (the backup
	// keys), and KitSites the sites it holds. Sites brought back from a kit
	// count as in it.
	KitAt    time.Time `json:"kitAt,omitempty"`
	KitSites []string  `json:"kitSites,omitempty"`
	// WebConfigFor is the version of Project OWN that last wrote the web
	// server's settings for every site. After an update they're written
	// again, so older sites get what's new.
	WebConfigFor string `json:"webConfigFor,omitempty"`
	// MailHost is the name the server gives when it sends email (its
	// reverse DNS should match). Empty: the first domain with email.
	MailHost string `json:"mailHost,omitempty"`
	// PreviewDomain is the owner's own wildcard domain for sites' preview
	// addresses (SITEID.PreviewDomain); empty: sslip.io with the public IP.
	PreviewDomain string `json:"previewDomain,omitempty"`
	// Syslog is the log server the server's logs are sent to, if any.
	Syslog    *Syslog   `json:"syslog,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// Syslog is where the server's logs go (the CA certificate, if any, is
// kept by the helper only).
type Syslog struct {
	Host     string    `json:"host"`
	Port     int       `json:"port"`
	Protocol string    `json:"protocol"`
	What     string    `json:"what"`
	OwnCA    bool      `json:"ownCa,omitempty"`
	Since    time.Time `json:"since"`
	By       string    `json:"by,omitempty"`
}

// Deploy connects a site to a Git repository.
type Deploy struct {
	SiteID     string      `json:"siteId"`
	Repo       string      `json:"repo"`
	Branch     string      `json:"branch"`
	WebDir     string      `json:"webDir"`
	Build      string      `json:"build"`
	Shared     []string    `json:"shared"`
	Auto       bool        `json:"auto"`       // deploy when the branch gets a push
	HookSecret string      `json:"hookSecret"` // checks that webhooks come from the repository's host
	History    []DeployRun `json:"history"`    // newest first, the last 20
}

// App is an app from the catalogue installed on this server.
type App struct {
	ID      string `json:"id"`
	Name    string `json:"name"`    // catalogue name, such as immich
	Version string `json:"version"` // the catalogue version it runs
	// Game servers: the public port the firewall opens ("25565/tcp"), the
	// memory given to the game, and the choices made when installing.
	Public    string   `json:"public,omitempty"`
	MorePorts []string `json:"morePorts,omitempty"` // a game's other ports, such as its query port
	// Custom is your own app's compose file and web service; nil for the catalogue's.
	Custom    *apps.CustomSpec  `json:"custom,omitempty"`
	MemoryMB  int               `json:"memoryMb,omitempty"`
	Options   map[string]string `json:"options,omitempty"`
	SiteID    string            `json:"siteId"`
	Port      int               `json:"port"`
	CreatedAt time.Time         `json:"createdAt"`
}

// DeployRun is one deploy, finished or not.
type DeployRun struct {
	Started  time.Time `json:"started"`
	Finished time.Time `json:"finished,omitempty"`
	By       string    `json:"by"` // a username, or "push" for a webhook
	OK       bool      `json:"ok"`
	Error    string    `json:"error,omitempty"`
	Release  string    `json:"release,omitempty"`
	Commit   string    `json:"commit,omitempty"`
	Message  string    `json:"message,omitempty"`
	Author   string    `json:"author,omitempty"`
}

type State struct {
	Version   int           `json:"version"`
	Settings  Settings      `json:"settings"`
	Users     []*User       `json:"users"`
	Tokens    []*Token      `json:"tokens"`
	Sites     []*Site       `json:"sites"`
	Databases []*Database   `json:"databases"`
	Plans     []*BackupPlan `json:"plans"`
	Deploys   []*Deploy     `json:"deploys,omitempty"`
	Apps      []*App        `json:"apps,omitempty"`
	// Email
	MailDomains []*MailDomain `json:"mailDomains,omitempty"`
	Mailboxes   []*Mailbox    `json:"mailboxes,omitempty"`
	MailAliases []*MailAlias  `json:"mailAliases,omitempty"`
	// Alerts: where to say when Doctor finds something wrong
	Alerts *Alerts `json:"alerts,omitempty"`
}

// Alerts tell people when Doctor finds a problem on the server, and when
// it's fixed, by email or a chat webhook.
type Alerts struct {
	Channels []*AlertChannel `json:"channels,omitempty"`
	Warnings bool            `json:"warnings,omitempty"` // warnings too, not only problems
	// SMTP sends alert emails; nil sends them through this server's own email.
	SMTP  *AlertSMTP             `json:"smtp,omitempty"`
	State map[string]*AlertState `json:"state,omitempty"` // by Doctor check ID
	Log   []AlertEvent           `json:"log,omitempty"`   // newest first, the last 50
}

// AlertChannel is one place alerts go.
type AlertChannel struct {
	ID      string     `json:"id"`
	Kind    string     `json:"kind"`             // email, discord, slack, telegram, ntfy, webhook
	Target  string     `json:"target"`           // an email address, a webhook URL, or a Telegram bot token
	ChatID  string     `json:"chatId,omitempty"` // Telegram's chat
	LastOK  *time.Time `json:"lastOk,omitempty"`
	LastErr string     `json:"lastErr,omitempty"`
}

// AlertSMTP is the mail server alert emails go through.
type AlertSMTP struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	From     string `json:"from"`
}

// AlertState is what alerts know of one Doctor check that isn't well.
type AlertState struct {
	Title    string    `json:"title"`
	Detail   string    `json:"detail,omitempty"`
	Fix      string    `json:"fix,omitempty"`
	Level    string    `json:"level"`
	Since    time.Time `json:"since"`
	Bad      int       `json:"bad"`  // checks in a row that found it
	Good     int       `json:"good"` // checks in a row that didn't, since
	Notified bool      `json:"notified"`
}

// AlertEvent is one alert sent (or tried).
type AlertEvent struct {
	At       time.Time `json:"at"`
	Problems []string  `json:"problems,omitempty"`
	Fixed    []string  `json:"fixed,omitempty"`
	Test     bool      `json:"test,omitempty"`
	Sent     int       `json:"sent"`   // channels that took it
	Failed   int       `json:"failed"` // channels that didn't
}

// DeployFor returns a site's Git settings, or nil.
func (st *State) DeployFor(siteID string) *Deploy {
	for _, d := range st.Deploys {
		if d.SiteID == siteID {
			return d
		}
	}
	return nil
}

// Store guards the state with a lock and saves every change.
type Store struct {
	mu   sync.RWMutex
	path string
	st   *State
}

var ErrNotFound = errors.New("not found")

// Open loads the state file, or starts a new one if it doesn't exist yet.
func Open(path string) (*Store, error) {
	s := &Store{path: path, st: &State{Version: 1, Settings: Settings{CreatedAt: time.Now().UTC()}}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, s.save()
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, s.st); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", path, err)
	}
	return s, nil
}

// View runs fn with read access to the state. fn must not keep references.
func (s *Store) View(fn func(*State)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fn(s.st)
}

// Update runs fn with write access and saves the result. If fn fails or the
// save fails, the change is thrown away.
func (s *Store) Update(fn func(*State) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	before, err := json.Marshal(s.st)
	if err != nil {
		return err
	}
	if err := fn(s.st); err != nil {
		s.restore(before)
		return err
	}
	if err := s.save(); err != nil {
		s.restore(before)
		return err
	}
	return nil
}

func (s *Store) restore(b []byte) {
	st := &State{}
	if json.Unmarshal(b, st) == nil {
		s.st = st
	}
}

func (s *Store) save() error {
	b, err := json.MarshalIndent(s.st, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

// ---- lookups (call inside View or Update)

func (st *State) UserByName(name string) *User {
	for _, u := range st.Users {
		if u.Username == name {
			return u
		}
	}
	return nil
}

func (st *State) UserByID(id string) *User {
	for _, u := range st.Users {
		if u.ID == id {
			return u
		}
	}
	return nil
}

func (st *State) TokenByID(id string) *Token {
	for _, t := range st.Tokens {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (st *State) SiteByID(id string) *Site {
	for _, x := range st.Sites {
		if x.ID == id {
			return x
		}
	}
	return nil
}

// SiteByDomain finds a site (not in the bin) answering to domain or an alias.
func (st *State) SiteByDomain(d string) *Site {
	for _, x := range st.Sites {
		if x.DeletedAt != nil {
			continue
		}
		if x.Domain == d {
			return x
		}
		for _, a := range x.Aliases {
			if a == d {
				return x
			}
		}
	}
	return nil
}

func (st *State) DatabaseByName(name string) *Database {
	for _, d := range st.Databases {
		if d.Name == name {
			return d
		}
	}
	return nil
}

func (st *State) PlanFor(siteID string) *BackupPlan {
	for _, p := range st.Plans {
		if p.SiteID == siteID {
			return p
		}
	}
	return nil
}

// LiveSites returns the sites not in the bin, sorted by domain.
func (st *State) LiveSites() []*Site {
	var out []*Site
	for _, x := range st.Sites {
		if x.DeletedAt == nil {
			out = append(out, x)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Domain < out[j].Domain })
	return out
}

// Owners counts enabled owners; the last one can't be removed or demoted.
func (st *State) Owners() int {
	n := 0
	for _, u := range st.Users {
		if u.Role == RoleOwner && !u.Disabled {
			n++
		}
	}
	return n
}
