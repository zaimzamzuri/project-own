package mail

import (
	"strings"
	"testing"
)

const bcrypt = "{BLF-CRYPT}$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

func sample() *Config {
	return &Config{
		Hostname: "Example.com",
		Domains:  []Domain{{Name: "example.com"}, {Name: "shop.example.net"}},
		Mailboxes: []Mailbox{
			{Address: "Alice@Example.com", Hash: bcrypt, QuotaMB: 500},
			{Address: "bob@example.com", Hash: "{SHA512-CRYPT}$6$rounds=5000$saltsalt$" + strings.Repeat("a", 86)},
		},
		Aliases: []Alias{{Address: "info@example.com", To: []string{"alice@example.com", "Someone@Gmail.com"}}},
	}
}

func TestValidate(t *testing.T) {
	c := sample()
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Mailboxes[0].Address != "alice@example.com" || c.Aliases[0].To[1] != "someone@gmail.com" {
		t.Errorf("addresses should be lower case: %+v", c)
	}
	bad := map[string]func(c *Config){
		"an address with a colon":       func(c *Config) { c.Mailboxes[0].Address = "a:b@example.com" },
		"a hash that could add a field": func(c *Config) { c.Mailboxes[0].Hash = bcrypt + ":0:0" },
		"a plain-text password":         func(c *Config) { c.Mailboxes[0].Hash = "{PLAIN}secret-password-here-123" },
		"a new line":                    func(c *Config) { c.Mailboxes[0].Address = "alice@example.com\nroot@example.com" },
		"a domain without email":        func(c *Config) { c.Mailboxes[0].Address = "alice@other.org" },
		"a mailbox twice":               func(c *Config) { c.Mailboxes[1].Address = "ALICE@example.com" },
		"a forward over a mailbox":      func(c *Config) { c.Aliases[0].Address = "bob@example.com" },
		"a forward to nowhere":          func(c *Config) { c.Aliases[0].To = nil },
		"a bad forward target":          func(c *Config) { c.Aliases[0].To = []string{"not an address"} },
		"a bad host name":               func(c *Config) { c.Hostname = "a b" },
		"a domain twice":                func(c *Config) { c.Domains = append(c.Domains, Domain{Name: "example.com"}) },
		"dots in a row":                 func(c *Config) { c.Mailboxes[0].Address = "a..b@example.com" },
	}
	for name, change := range bad {
		c := sample()
		change(c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestFiles(t *testing.T) {
	for _, v24 := range []bool{false, true} {
		c := sample()
		c.Dovecot24, c.VmailUID = v24, 998
		if err := c.Validate(); err != nil {
			t.Fatal(err)
		}
		c.Domains[0].Cert, c.Domains[0].Key = "/etc/own/ssl/example.com/fullchain.pem", "/etc/own/ssl/example.com/key.pem"
		f := c.Files()
		users := f[UsersFile]
		quota := "userdb_quota_rule=*:storage=500M"
		if v24 {
			quota = "userdb_quota_storage_size=500M"
		}
		if !strings.Contains(users, "alice@example.com:"+bcrypt+"::::::"+quota+"\n") || strings.Count(users, "\n") != 2 {
			t.Errorf("v24=%v users file:\n%s", v24, users)
		}
		conf := f[DovecotConf]
		if v24 != strings.Contains(conf, "dovecot_config_version = 2.4.0") || v24 != strings.Contains(conf, "passwd_file_path") {
			t.Errorf("v24=%v: wrong settings language:\n%s", v24, conf)
		}
		for _, want := range []string{"first_valid_uid = 998", "local_name example.com {", "local_name shop.example.net {", "/etc/own/ssl/example.com/fullchain.pem", "ssl = required"} {
			if !strings.Contains(conf, want) {
				t.Errorf("v24=%v dovecot.conf lacks %q", v24, want)
			}
		}
		if !strings.Contains(f[PostfixDir+"/sni"], "shop.example.net "+DefaultKey+" "+DefaultCert) {
			t.Errorf("a domain without its own certificate should use the default one:\n%s", f[PostfixDir+"/sni"])
		}
		// a forward's own mailboxes may send as it; outside addresses can't
		if s := f[PostfixDir+"/senders"]; !strings.Contains(s, "info@example.com alice@example.com\n") || strings.Contains(s, "gmail") {
			t.Errorf("senders:\n%s", s)
		}
		if !strings.Contains(f[PostfixDir+"/aliases"], "info@example.com alice@example.com, someone@gmail.com") {
			t.Errorf("aliases:\n%s", f[PostfixDir+"/aliases"])
		}
		if !strings.Contains(f[DKIMDir+"/signingtable"], "*@example.com own._domainkey.example.com") ||
			!strings.Contains(f[DKIMDir+"/keytable"], "own._domainkey.example.com example.com:own:/etc/opendkim/keys/example.com/own.private") {
			t.Errorf("DKIM tables:\n%s\n%s", f[DKIMDir+"/signingtable"], f[DKIMDir+"/keytable"])
		}
	}
}

func TestPostfixSettings(t *testing.T) {
	main := strings.Join(sample().PostfixMain(), "\n")
	if !strings.Contains(main, "reject_unauth_destination") || strings.Contains(main, "defer_unauth_destination") {
		t.Error("relaying must be refused outright")
	}
	_, params := PostfixServices()
	p := strings.Join(params, "\n")
	for _, want := range []string{"submission/inet/smtpd_sender_restrictions=reject_sender_login_mismatch", "submissions/inet/smtpd_tls_wrappermode=yes", "submission/inet/smtpd_tls_security_level=encrypt"} {
		if !strings.Contains(p, want) {
			t.Errorf("submission lacks %s", want)
		}
	}
}

func TestRecords(t *testing.T) {
	r := Records("example.com", "MIIBIjAN", "203.0.113.7")
	if len(r) != 4 || r[0].Value != "10 example.com" || r[1].Value != "v=spf1 ip4:203.0.113.7 a mx ~all" ||
		r[2].Name != "own._domainkey.example.com" || !strings.HasSuffix(r[2].Value, "p=MIIBIjAN") || r[3].Name != "_dmarc.example.com" {
		t.Errorf("records: %+v", r)
	}
}

func TestSpamFilter(t *testing.T) {
	for _, v24 := range []bool{false, true} {
		c := sample()
		c.Dovecot24 = v24
		if err := c.Validate(); err != nil {
			t.Fatal(err)
		}
		f := c.Files()
		if _, ok := f[SpamSieve]; ok || strings.Contains(f[DovecotConf], "sieve") {
			t.Errorf("v24=%v: Sieve set up without the spam filter", v24)
		}
		if m := strings.Join(c.PostfixMain(), "\n"); strings.Contains(m, "11332") {
			t.Error("Rspamd used without the spam filter")
		}
		c.Spam = true
		f = c.Files()
		conf := f[DovecotConf]
		want := "sieve_before = " + SpamSieve
		if v24 {
			want = "path = " + SpamSieve
		}
		if !strings.Contains(conf, want) || !strings.Contains(conf, "protocol lmtp {") {
			t.Errorf("v24=%v: the spam script isn't run on delivery:\n%s", v24, conf)
		}
		if !strings.Contains(f[SpamSieve], `fileinto :create "Junk"`) {
			t.Errorf("spam files: %v", f[SpamSieve])
		}
		// It learns: Bayes in its own store, the controller only on a socket
		// (in override.d, so it replaces Rspamd's own port), never a port.
		ctl := f[RspamdOverride+"/worker-controller.inc"]
		if !strings.Contains(ctl, `bind_socket = "`+ControllerSock+` mode=0600"`) || strings.Contains(f[RspamdLocal+"/worker-controller.inc"], "bind") {
			t.Errorf("controller:\n%s", ctl)
		}
		for path, text := range f {
			if strings.Contains(text, "11334") || strings.Contains(text, "localhost:") {
				t.Errorf("%s opens a port: %s", path, text)
			}
		}
		// an old LuaJIT on ARM crashes Rspamd: its rules aren't compiled there
		if mh := f[RspamdLocal+"/milter_headers.conf"]; !strings.Contains(mh, "jit.arch == 'arm64' and jit.version:find('beta', 1, true) then jit.off()") || strings.Contains(strings.SplitN(mh, "\n", 3)[1], "own-no-jit") {
			t.Errorf("milter_headers.conf:\n%s", mh)
		}
		// it teaches itself spam only from mail it refuses
		if bayes := f[RspamdLocal+"/classifier-bayes.conf"]; !strings.Contains(bayes, `servers = "`+StoreSocket+`"`) || !strings.Contains(bayes, "autolearn {") ||
			!strings.Contains(bayes, "spam_threshold = 15.0;") || !strings.Contains(f[RspamdLocal+"/actions.conf"], "reject = 15;") {
			t.Errorf("bayes:\n%s", bayes)
		}
		if !strings.Contains(f[LearnDir+"/learn-spam.sh"], "rspamc -h "+ControllerSock+" learn_spam") || !strings.Contains(f[LearnDir+"/learn-ham.sh"], "learn_ham") ||
			!strings.Contains(f[LearnDir+"/report-ham.sieve"], `["Trash", "Junk"]`) {
			t.Error("the learning scripts are missing")
		}
		// Dovecot 2.3 makes no folder for a socket: its sockets sit in its run folder
		from, listener := "imapsieve_mailbox2_from = Junk", "sieve_pipe_socket_dir = .\n"
		if v24 {
			from, listener = "imapsieve_from Junk {", "sieve_pipe_socket_dir = sieve-pipe\n"
		}
		dir := "sieve-pipe/"
		if !v24 {
			dir = ""
		}
		for _, w := range []string{from, listener, "imap_sieve", "service own-learn-spam {", "user = " + RspamdUser, "unix_listener " + dir + "learn-ham {\n    user = " + VmailUser} {
			if !strings.Contains(conf, w) {
				t.Errorf("v24=%v: Dovecot doesn't learn: no %q", v24, w)
			}
		}
		c.Spam = false
		if conf := c.Files()[DovecotConf]; strings.Contains(conf, "imap_sieve") || strings.Contains(conf, "own-learn") {
			t.Errorf("v24=%v: learning set up without the spam filter", v24)
		}
		c.Spam = true
		m := strings.Join(c.PostfixMain(), "\n") + "\n"
		// Rspamd checks before OpenDKIM signs; the server's own mail isn't checked
		if !strings.Contains(m, "smtpd_milters = inet:127.0.0.1:11332, inet:127.0.0.1:8891") || !strings.Contains(m, "non_smtpd_milters = inet:127.0.0.1:8891\n") {
			t.Errorf("milters:\n%s", m)
		}
	}
}
