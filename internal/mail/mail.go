// Package mail writes the settings of Project OWN's email: Postfix receives
// and sends, Dovecot keeps the mailboxes (IMAP) and checks passwords, and
// OpenDKIM signs outgoing mail. All three come from the system's own
// packages. Everything here is pure: it checks a Config and renders files,
// and the helper writes them.
//
// Each mail domain is one of the server's sites, so MX points at the site's
// own domain and mail uses the site's certificate.
package mail

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/projectownhq/own/internal/validate"
)

// Paths on the server.
const (
	VmailRoot   = "/var/vmail" // VmailRoot/DOMAIN/USER/Maildir
	VmailUser   = "vmail"
	UsersFile   = "/etc/dovecot/own-users"
	DovecotConf = "/etc/dovecot/dovecot.conf"
	PostfixDir  = "/etc/postfix/own"
	DKIMDir     = "/etc/opendkim/own"
	DKIMKeys    = "/etc/opendkim/keys" // DKIMKeys/DOMAIN/Selector.private
	DKIMConf    = "/etc/opendkim.conf"
	DKIMDropIn  = "/etc/systemd/system/opendkim.service.d/own.conf"
	DefaultCert = "/etc/own/mail/default.pem" // until a domain has its own
	DefaultKey  = "/etc/own/mail/default.key"
	Selector    = "own" // DKIM: own._domainkey.DOMAIN
	DKIMPort    = 8891
	// The spam filter: Rspamd checks mail as a milter, and a Sieve script
	// in Dovecot files what it marks into each mailbox's Junk folder.
	RspamdPort  = 11332
	RspamdLocal = "/etc/rspamd/local.d"
	SpamSieve   = "/etc/dovecot/own-spam.sieve"
	// It learns: Bayes statistics in a store of its own (Valkey or Redis
	// on a socket only Rspamd can open), from mail that's clearly spam or
	// clearly not, and from what people move into and out of Junk. Moves
	// reach Rspamd's controller, which listens only on a socket of its own,
	// through two Dovecot services that run as Rspamd's user.
	RspamdOverride = "/etc/rspamd/override.d"
	RspamdUser     = "_rspamd"
	StoreSocket    = "/run/own-spam-store/store.sock"
	ControllerSock = "/run/rspamd/controller.sock"
	LearnDir       = "/etc/dovecot/own-learn" // the Sieve scripts and the programs they reach
)

// Config is all of the server's email.
type Config struct {
	Hostname  string    `json:"hostname"` // how the server introduces itself when it sends
	Domains   []Domain  `json:"domains"`
	Mailboxes []Mailbox `json:"mailboxes"`
	Aliases   []Alias   `json:"aliases"`
	// NoSpam leaves the spam filter out even though it's installed: the
	// panel sets it just before removing the filter, so Dovecot never
	// points at a Sieve plugin that's gone.
	NoSpam bool `json:"noSpam,omitempty"`

	// Set by the helper from the installed system, not by the panel.
	Dovecot24 bool `json:"-"`
	VmailUID  int  `json:"-"`
	Spam      bool `json:"-"` // Rspamd and Dovecot's Sieve plugin are installed
}

// Domain is a domain that has email.
type Domain struct {
	Name string `json:"name"`
	// Cert and Key are its site's certificate files, used when a mail app
	// connects by this name. The helper fills them in from where it keeps
	// certificates, never from the panel.
	Cert string `json:"-"`
	Key  string `json:"-"`
}

// Mailbox is one email account. Hash is its password hash in Dovecot's
// form, such as {BLF-CRYPT}$2a$10$...
type Mailbox struct {
	Address string `json:"address"`
	Hash    string `json:"hash"`
	QuotaMB int    `json:"quotaMb,omitempty"` // 0: no limit
}

// Alias forwards an address to one or more others, here or elsewhere.
type Alias struct {
	Address string   `json:"address"`
	To      []string `json:"to"`
}

var (
	localRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9._+-]{0,62}[a-z0-9])?$`)
	// Hashes Dovecot checks: bcrypt (made here), and the crypt forms other
	// servers keep (cPanel uses SHA512-CRYPT). No colons or spaces, which
	// would break the users file.
	hashRe = regexp.MustCompile(`^\{(BLF-CRYPT|SHA512-CRYPT|SHA256-CRYPT|ARGON2ID)\}\$[A-Za-z0-9./$=,+-]{20,200}$`)
)

// ValidHash says whether Dovecot can check passwords against this hash, in
// Dovecot's form ({SCHEME}hash).
func ValidHash(h string) bool { return hashRe.MatchString(h) }

// Address checks an email address and returns it in lower case.
func Address(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	local, domain, ok := strings.Cut(s, "@")
	if !ok || !localRe.MatchString(local) || strings.Contains(local, "..") {
		return "", fmt.Errorf("%q isn't an email address Project OWN can use: letters, digits and . _ + - before the @", s)
	}
	if err := validate.Domain(domain); err != nil {
		return "", fmt.Errorf("%q isn't an email address: %v", s, err)
	}
	return s, nil
}

// Validate checks every field, so nothing odd reaches a settings file.
func (c *Config) Validate() error {
	c.Hostname = strings.ToLower(strings.TrimSpace(c.Hostname))
	if err := validate.Domain(c.Hostname); err != nil {
		return fmt.Errorf("mail server name: %v", err)
	}
	domains := map[string]bool{}
	for i, d := range c.Domains {
		d.Name = strings.ToLower(strings.TrimSpace(d.Name))
		c.Domains[i].Name = d.Name
		if err := validate.Domain(d.Name); err != nil {
			return err
		}
		if domains[d.Name] {
			return fmt.Errorf("%s is there twice", d.Name)
		}
		domains[d.Name] = true
		c.Domains[i].Cert, c.Domains[i].Key = "", ""
	}
	addrs := map[string]bool{}
	for i, m := range c.Mailboxes {
		a, err := Address(m.Address)
		if err != nil {
			return err
		}
		if !domains[domainOf(a)] {
			return fmt.Errorf("%s: its domain has no email here", a)
		}
		if addrs[a] {
			return fmt.Errorf("%s is there twice", a)
		}
		if !hashRe.MatchString(m.Hash) {
			return fmt.Errorf("%s: its password hash isn't one Project OWN can use", a)
		}
		if m.QuotaMB < 0 || m.QuotaMB > 10<<20 {
			return fmt.Errorf("%s: bad size limit", a)
		}
		addrs[a] = true
		c.Mailboxes[i].Address = a
	}
	for i, al := range c.Aliases {
		a, err := Address(al.Address)
		if err != nil {
			return err
		}
		if !domains[domainOf(a)] {
			return fmt.Errorf("%s: its domain has no email here", a)
		}
		if addrs[a] {
			return fmt.Errorf("%s is already a mailbox or a forward", a)
		}
		if len(al.To) == 0 || len(al.To) > 20 {
			return fmt.Errorf("%s: forward it to between 1 and 20 addresses", a)
		}
		for j, t := range al.To {
			to, err := Address(t)
			if err != nil {
				return err
			}
			c.Aliases[i].To[j] = to
		}
		addrs[a] = true
		c.Aliases[i].Address = a
	}
	return nil
}

func domainOf(addr string) string { _, d, _ := strings.Cut(addr, "@"); return d }

// Files renders every settings file, by path.
func (c *Config) Files() map[string]string {
	doms := c.sortedDomains()
	var domains, mailboxes, aliases, senders, sni, users, keys, signing strings.Builder
	for _, d := range doms {
		fmt.Fprintf(&domains, "%s OK\n", d.Name)
		fmt.Fprintf(&keys, "%s._domainkey.%s %s:%s:%s/%s/%s.private\n", Selector, d.Name, d.Name, Selector, DKIMKeys, d.Name, Selector)
		fmt.Fprintf(&signing, "*@%s %s._domainkey.%s\n", d.Name, Selector, d.Name) // refile: only * is special
		cert, key := c.certFor(d)
		fmt.Fprintf(&sni, "%s %s %s\n", d.Name, key, cert)
	}
	mbs := append([]Mailbox(nil), c.Mailboxes...)
	sort.Slice(mbs, func(i, j int) bool { return mbs[i].Address < mbs[j].Address })
	for _, m := range mbs {
		fmt.Fprintf(&mailboxes, "%s OK\n", m.Address)
		fmt.Fprintf(&senders, "%s %s\n", m.Address, m.Address)
		extra := ""
		if m.QuotaMB > 0 {
			if c.Dovecot24 {
				extra = fmt.Sprintf("userdb_quota_storage_size=%dM", m.QuotaMB)
			} else {
				extra = fmt.Sprintf("userdb_quota_rule=*:storage=%dM", m.QuotaMB)
			}
		}
		fmt.Fprintf(&users, "%s:%s::::::%s\n", m.Address, m.Hash, extra)
	}
	local := map[string]bool{}
	for _, m := range mbs {
		local[m.Address] = true
	}
	als := append([]Alias(nil), c.Aliases...)
	sort.Slice(als, func(i, j int) bool { return als[i].Address < als[j].Address })
	for _, a := range als {
		fmt.Fprintf(&aliases, "%s %s\n", a.Address, strings.Join(a.To, ", "))
		// The mailboxes a forward delivers to may send as it, too.
		var owners []string
		for _, t := range a.To {
			if local[t] {
				owners = append(owners, t)
			}
		}
		if len(owners) > 0 {
			fmt.Fprintf(&senders, "%s %s\n", a.Address, strings.Join(owners, ", "))
		}
	}
	files := map[string]string{
		PostfixDir + "/domains":   head + domains.String(),
		PostfixDir + "/mailboxes": head + mailboxes.String(),
		PostfixDir + "/aliases":   head + aliases.String(),
		PostfixDir + "/senders":   head + senders.String(),
		PostfixDir + "/sni":       head + sni.String(),
		UsersFile:                 users.String(), // passwd-file has no comments
		DovecotConf:               c.dovecotConf(),
		DKIMDir + "/keytable":     head + keys.String(),
		DKIMDir + "/signingtable": head + signing.String(),
		DKIMDir + "/trusted":      head + "127.0.0.1\n::1\nlocalhost\n",
		DKIMConf:                  dkimConf,
		DKIMDropIn:                dkimDropIn,
	}
	if c.Spam {
		for name, text := range rspamdFiles {
			files[RspamdLocal+"/"+name] = head + text
		}
		files[RspamdOverride+"/worker-controller.inc"] = head + controllerConf
		files[SpamSieve] = spamSieve
		for name, text := range learnFiles {
			files[LearnDir+"/"+name] = text
		}
	}
	return files
}

// LearnPrograms are the files in LearnDir that are programs, not scripts.
var LearnPrograms = []string{"learn-spam.sh", "learn-ham.sh"}

// The controller (which takes what to learn) only on a socket of its own,
// which only Rspamd's user can open: no web interface, no port. This file
// replaces Rspamd's own controller settings rather than adding to them.
const controllerConf = `enabled = true;
bind_socket = "` + ControllerSock + ` mode=0600";
`

// What people move into Junk is learned as spam; what they move out of it,
// except to the trash, as not spam.
var learnFiles = map[string]string{
	"report-spam.sieve": `# Written by Project OWN. Don't edit: the panel rewrites this file.
require ["vnd.dovecot.pipe", "copy", "imapsieve"];
pipe :copy "learn-spam";
`,
	"report-ham.sieve": `# Written by Project OWN. Don't edit: the panel rewrites this file.
require ["vnd.dovecot.pipe", "copy", "imapsieve", "environment", "variables"];
if environment :matches "imap.mailbox" "*" {
  set "mailbox" "${1}";
}
if string "${mailbox}" ["Trash", "Junk"] {
  stop;
}
pipe :copy "learn-ham";
`,
	// Dovecot hands each moved message to these on their input. They must
	// read it all and succeed even when Rspamd is down, or the move fails.
	"learn-spam.sh": "#!/bin/sh\n# Written by Project OWN. Don't edit: the panel rewrites this file.\n/usr/bin/rspamc -h " + ControllerSock + " learn_spam >/dev/null 2>&1 || cat >/dev/null\nexit 0\n",
	"learn-ham.sh":  "#!/bin/sh\n# Written by Project OWN. Don't edit: the panel rewrites this file.\n/usr/bin/rspamc -h " + ControllerSock + " learn_ham >/dev/null 2>&1 || cat >/dev/null\nexit 0\n",
}

// Rspamd's settings, on top of its own defaults. Mail that looks like spam
// is marked and goes to Junk, and only obvious spam is refused. No
// greylisting: the store is for Bayes only, so it's set there, not as
// Rspamd's Redis for everything.
var rspamdFiles = map[string]string{
	"actions.conf": `reject = 15;
add_header = 6;
greylist = null;
`,
	// The controller's settings are in override.d (controllerConf): one
	// here would be added to Rspamd's own, which listen on a port.
	"worker-controller.inc": "",
	// Bayes learns by itself only from what's certain: mail Rspamd refuses
	// (15 points or more) as spam, and mail with a score at or below -0.5
	// as not spam. It says nothing until it has learned 200 of each.
	"classifier-bayes.conf": `backend = "redis";
servers = "` + StoreSocket + `";
new_schema = true;
expire = 8640000;
min_learns = 200;
autolearn {
  spam_threshold = 15.0;
  ham_threshold = -0.5;
  check_balance = true;
  min_balance = 0.9;
}
`,
	// One process each, not one per processor: about 95 MB in all.
	"worker-normal.inc": `count = 1;
`,
	"worker-proxy.inc": `count = 1;
`,
	// Only the server itself counts as local. Rspamd's default also trusts
	// every private network, which would wave through mail from anything
	// else on the LAN (or the Docker networks) unchecked.
	"options.inc": `local_addrs = "127.0.0.0/8, ::1";
`,
	// Every message says how it scored; spam is marked "X-Spam: Yes" (any
	// such header the sender wrote is removed first).
	//
	// The custom part isn't a header: it's the one setting whose code Rspamd
	// runs as it starts. LuaJIT's old betas (Ubuntu 22.04 has one) compile
	// Rspamd's rules to wrong machine code on ARM, which crashes it on some
	// mail from outside; after a few tries the mail arrives unchecked. There,
	// the rules run without being compiled.
	"milter_headers.conf": `use = ["x-spam-status", "authentication-results", "spam-header"];
skip_local = false;
routines {
  spam-header {
    header = "X-Spam";
    value = "Yes";
    remove = 1;
  }
}
custom {
  own-no-jit = "if jit and jit.arch == 'arm64' and jit.version:find('beta', 1, true) then jit.off() end return function() end";
}
`,
}

// Mail Rspamd marks with "X-Spam: Yes" goes to the Junk folder.
const spamSieve = `# Written by Project OWN. Don't edit: the panel rewrites this file.
require ["fileinto", "mailbox"];
if header :is "X-Spam" "Yes" {
  fileinto :create "Junk";
  stop;
}
`

// Maps are the Postfix lookup tables among Files, to be compiled with
// postmap (sni with -F, which reads the certificate files into it).
var Maps = []string{"domains", "mailboxes", "aliases", "senders", "sni"}

const head = "# Written by Project OWN. Don't edit: the panel rewrites this file.\n"

func (c *Config) sortedDomains() []Domain {
	doms := append([]Domain(nil), c.Domains...)
	sort.Slice(doms, func(i, j int) bool { return doms[i].Name < doms[j].Name })
	return doms
}

func (c *Config) certFor(d Domain) (cert, key string) {
	if d.Cert != "" {
		return d.Cert, d.Key
	}
	return DefaultCert, DefaultKey
}

// PostfixMain are the main.cf settings, for `postconf -e`.
func (c *Config) PostfixMain() []string {
	return []string{
		"myhostname = " + c.Hostname,
		"mydestination = localhost",
		"virtual_mailbox_domains = hash:" + PostfixDir + "/domains",
		"virtual_mailbox_maps = hash:" + PostfixDir + "/mailboxes",
		"virtual_alias_maps = hash:" + PostfixDir + "/aliases",
		"virtual_transport = lmtp:unix:private/dovecot-lmtp",
		"smtpd_sasl_type = dovecot",
		"smtpd_sasl_path = private/auth",
		"smtpd_sender_login_maps = hash:" + PostfixDir + "/senders",
		"smtpd_tls_cert_file = " + DefaultCert,
		"smtpd_tls_key_file = " + DefaultKey,
		"smtpd_tls_security_level = may",
		"smtpd_tls_mandatory_protocols = >=TLSv1.2",
		"tls_server_sni_maps = hash:" + PostfixDir + "/sni",
		"smtp_tls_security_level = may",
		"smtpd_helo_required = yes",
		"disable_vrfy_command = yes",
		"message_size_limit = 52428800",
		"mailbox_size_limit = 0",
		// Only the server itself and signed-in people may send elsewhere.
		"smtpd_relay_restrictions = permit_mynetworks, permit_sasl_authenticated, reject_unauth_destination",
		"smtpd_recipient_restrictions = permit_mynetworks, permit_sasl_authenticated, reject_unauth_destination, reject_non_fqdn_recipient, reject_unknown_recipient_domain",
		"smtpd_sender_restrictions = reject_non_fqdn_sender, reject_unknown_sender_domain",
		// If a milter is down, mail still flows, unchecked or unsigned.
		"milter_default_action = accept",
		"milter_protocol = 6",
		"smtpd_milters = " + c.smtpdMilters(),
		// Mail the server makes itself is signed, not checked for spam.
		fmt.Sprintf("non_smtpd_milters = inet:127.0.0.1:%d", DKIMPort),
	}
}

// smtpdMilters: Rspamd first (it checks), then OpenDKIM (it signs what's
// sent from the submission ports).
func (c *Config) smtpdMilters() string {
	dkim := fmt.Sprintf("inet:127.0.0.1:%d", DKIMPort)
	if c.Spam {
		return fmt.Sprintf("inet:127.0.0.1:%d, %s", RspamdPort, dkim)
	}
	return dkim
}

// PostfixServices are the submission ports (587 with STARTTLS, 465 with
// TLS from the start), for `postconf -M` and `postconf -P`: only signed-in
// people, who may send only as their own addresses.
func PostfixServices() (services []string, params []string) {
	for _, svc := range []string{"submission", "submissions"} {
		services = append(services, fmt.Sprintf("%s/inet=%s inet n - y - - smtpd", svc, svc))
		for _, p := range []string{
			"syslog_name=postfix/" + svc,
			"smtpd_sasl_auth_enable=yes",
			"smtpd_tls_auth_only=yes",
			"smtpd_client_restrictions=permit_sasl_authenticated,reject",
			"smtpd_sender_restrictions=reject_sender_login_mismatch",
			"smtpd_relay_restrictions=permit_sasl_authenticated,reject",
			"smtpd_recipient_restrictions=permit_sasl_authenticated,reject",
			"milter_macro_daemon_name=ORIGINATING",
		} {
			params = append(params, svc+"/inet/"+p)
		}
	}
	params = append(params, "submission/inet/smtpd_tls_security_level=encrypt", "submissions/inet/smtpd_tls_wrappermode=yes")
	return services, params
}

const dkimConf = `# Written by Project OWN. Don't edit: the panel rewrites this file.
Syslog                  yes
UMask                   007
Mode                    sv
Socket                  inet:8891@127.0.0.1
PidFile                 /run/opendkim/opendkim.pid
UserID                  opendkim
Canonicalization        relaxed/simple
OversignHeaders         From
KeyTable                file:/etc/opendkim/own/keytable
SigningTable            refile:/etc/opendkim/own/signingtable
InternalHosts           /etc/opendkim/own/trusted
ExternalIgnoreList      /etc/opendkim/own/trusted
`

// Some systems start OpenDKIM with a socket of their own on its command
// line; this makes it read only the settings above.
const dkimDropIn = `# Written by Project OWN.
[Service]
ExecStart=
ExecStart=/usr/sbin/opendkim -x /etc/opendkim.conf
`

// Dovecot's settings. Dovecot 2.4 (Debian 13) has a new settings language,
// so each version gets its own.
func (c *Config) dovecotConf() string {
	var b strings.Builder
	b.WriteString(head)
	v24 := c.Dovecot24
	if v24 {
		b.WriteString("dovecot_config_version = 2.4.0\ndovecot_storage_version = 2.4.0\n\nprotocols {\n  imap = yes\n  lmtp = yes\n}\n")
	} else {
		b.WriteString("protocols = imap lmtp\n")
	}
	b.WriteString("log_path = syslog\n\n")
	if v24 {
		fmt.Fprintf(&b, `auth_allow_cleartext = no
auth_mechanisms = plain login
auth_username_format = %%{user | lower}

passdb passwd-file {
  passwd_file_path = %[1]s
}
userdb passwd-file {
  passwd_file_path = %[1]s
  fields {
    uid:default = %[2]s
    gid:default = %[2]s
    home:default = %[3]s/%%{user | domain}/%%{user | username}
  }
}

first_valid_uid = %[4]d
mail_uid = %[2]s
mail_gid = %[2]s
mail_driver = maildir
mail_home = %[3]s/%%{user | domain}/%%{user | username}
mail_path = ~/Maildir
mailbox_list_index = yes
`, UsersFile, VmailUser, VmailRoot, c.VmailUID)
	} else {
		fmt.Fprintf(&b, `disable_plaintext_auth = yes
auth_mechanisms = plain login
auth_username_format = %%Lu

passdb {
  driver = passwd-file
  args = %[1]s
}
userdb {
  driver = passwd-file
  args = %[1]s
  default_fields = uid=%[2]s gid=%[2]s home=%[3]s/%%d/%%n
}

first_valid_uid = %[4]d
mail_uid = %[2]s
mail_gid = %[2]s
mail_location = maildir:~/Maildir
mailbox_list_index = yes
`, UsersFile, VmailUser, VmailRoot, c.VmailUID)
	}
	b.WriteString("\nnamespace inbox {\n  inbox = yes\n")
	for _, mb := range []string{"Drafts", "Sent", "Junk", "Trash"} {
		fmt.Fprintf(&b, "  mailbox %s {\n    special_use = \\%s\n    auto = subscribe\n  }\n", mb, mb)
	}
	b.WriteString("}\n\n")
	if v24 {
		imapSieve := ""
		if c.Spam {
			imapSieve = "    imap_sieve = yes\n"
		}
		b.WriteString("mail_plugins {\n  quota = yes\n}\nprotocol imap {\n  mail_plugins {\n    imap_quota = yes\n" + imapSieve + "  }\n}\nquota \"User quota\" {\n}\n\n")
	} else {
		imapSieve := ""
		if c.Spam {
			imapSieve = " imap_sieve"
		}
		b.WriteString("mail_plugins = $mail_plugins quota\nprotocol imap {\n  mail_plugins = $mail_plugins imap_quota" + imapSieve + "\n}\nplugin {\n  quota = count:User quota\n  quota_vsizes = yes\n}\n\n")
	}
	if c.Spam {
		// Delivery runs the spam script before anything else.
		if v24 {
			fmt.Fprintf(&b, "protocol lmtp {\n  mail_plugins {\n    sieve = yes\n  }\n}\nsieve_script own_spam {\n  type = before\n  path = %s\n}\n\n", SpamSieve)
			// Moving into Junk, and out of it, is learned.
			fmt.Fprintf(&b, `sieve_plugins {
  sieve_imapsieve = yes
  sieve_extprograms = yes
}
sieve_global_extensions {
  vnd.dovecot.pipe = yes
  vnd.dovecot.environment = yes
}
sieve_pipe_socket_dir = sieve-pipe
mailbox Junk {
  sieve_script own_report_spam {
    type = before
    cause = copy
    path = %[1]s/report-spam.sieve
  }
}
imapsieve_from Junk {
  sieve_script own_report_ham {
    type = before
    cause = copy
    path = %[1]s/report-ham.sieve
  }
}

`, LearnDir)
		} else {
			fmt.Fprintf(&b, "protocol lmtp {\n  mail_plugins = $mail_plugins sieve\n}\nplugin {\n  sieve_before = %s\n}\n\n", SpamSieve)
			fmt.Fprintf(&b, `plugin {
  sieve_plugins = sieve_imapsieve sieve_extprograms
  sieve_global_extensions = +vnd.dovecot.pipe +vnd.dovecot.environment
  sieve_pipe_socket_dir = .
  imapsieve_mailbox1_name = Junk
  imapsieve_mailbox1_causes = COPY
  imapsieve_mailbox1_before = file:%[1]s/report-spam.sieve
  imapsieve_mailbox2_name = *
  imapsieve_mailbox2_from = Junk
  imapsieve_mailbox2_causes = COPY
  imapsieve_mailbox2_before = file:%[1]s/report-ham.sieve
}

`, LearnDir)
		}
		// Each runs as Rspamd's user, the only one that can reach its
		// controller; Dovecot's mail processes (vmail) reach only these.
		// Dovecot 2.3 doesn't make folders for sockets, so there they sit
		// in its own run folder.
		dir := "sieve-pipe/"
		if !v24 {
			dir = ""
		}
		for _, kind := range []string{"spam", "ham"} {
			fmt.Fprintf(&b, "service own-learn-%[1]s {\n  executable = script %[2]s/learn-%[1]s.sh\n  user = %[3]s\n  unix_listener %[5]slearn-%[1]s {\n    user = %[4]s\n    mode = 0600\n  }\n}\n", kind, LearnDir, RspamdUser, VmailUser, dir)
		}
		b.WriteString("\n")
	}
	certSetting := func(indent, cert, key string) string {
		if v24 {
			return fmt.Sprintf("%sssl_server_cert_file = %s\n%sssl_server_key_file = %s\n", indent, cert, indent, key)
		}
		return fmt.Sprintf("%sssl_cert = <%s\n%sssl_key = <%s\n", indent, cert, indent, key)
	}
	b.WriteString("ssl = required\nssl_min_protocol = TLSv1.2\n")
	b.WriteString(certSetting("", DefaultCert, DefaultKey))
	for _, d := range c.sortedDomains() {
		cert, key := c.certFor(d)
		fmt.Fprintf(&b, "local_name %s {\n%s}\n", d.Name, certSetting("  ", cert, key))
	}
	b.WriteString(`
service lmtp {
  unix_listener /var/spool/postfix/private/dovecot-lmtp {
    mode = 0600
    user = postfix
    group = postfix
  }
}
service auth {
  unix_listener /var/spool/postfix/private/auth {
    mode = 0660
    user = postfix
    group = postfix
  }
}
`)
	return b.String()
}

// DNSRecord is a record a mail domain needs.
type DNSRecord struct {
	Type  string `json:"type"` // MX, TXT
	Name  string `json:"name"`
	Value string `json:"value"`
	Why   string `json:"why"`
}

// Records lists the DNS records a domain needs for its email, given its
// DKIM public key (base64) and the server's IPv4 address, if known.
func Records(domain, dkimKey, ipv4 string) []DNSRecord {
	spf := "v=spf1 a mx ~all"
	if ipv4 != "" {
		spf = "v=spf1 ip4:" + ipv4 + " a mx ~all"
	}
	recs := []DNSRecord{
		{Type: "MX", Name: domain, Value: "10 " + domain, Why: "Mail for the domain comes to this server."},
		{Type: "TXT", Name: domain, Value: spf, Why: "SPF: this server may send the domain's mail."},
	}
	if dkimKey != "" {
		recs = append(recs, DNSRecord{Type: "TXT", Name: Selector + "._domainkey." + domain, Value: "v=DKIM1; k=rsa; p=" + dkimKey,
			Why: "DKIM: receivers can check mail really came from here."})
	}
	recs = append(recs, DNSRecord{Type: "TXT", Name: "_dmarc." + domain, Value: "v=DMARC1; p=quarantine; adkim=r; aspf=r",
		Why: "DMARC: mail that fails those checks is treated as spam."})
	return recs
}

// ErrNoMail is returned when email isn't installed.
var ErrNoMail = errors.New("email isn't installed on this server; install it under Packages")
