package cpanel

import (
	"strings"
	"testing"
)

const mainYAML = `---
addon_domains:
  shop.example.net: shop.acme.example.com
cp_php_magic_include_path.conf: 0
main_domain: acme.example.com
parked_domains:
  - acme.example.org
sub_domains:
  - shop.acme.example.com
  - blog.acme.example.com
`

const grants = `GRANT USAGE ON *.* TO 'acme'@'localhost' IDENTIFIED BY PASSWORD '*AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA';
GRANT ALL PRIVILEGES ON ` + "`acme\\_%`" + `.* TO 'acme'@'localhost';
GRANT USAGE ON *.* TO 'acme_wp'@'localhost' IDENTIFIED BY PASSWORD '*2470C0C06DEE42FD1618BB99005ADCA2EC9D1E19';
GRANT ALL PRIVILEGES ON ` + "`acme\\_wp`" + `.* TO 'acme_wp'@'localhost';
GRANT ALL PRIVILEGES ON ` + "`acme\\_wp`" + `.* TO 'acme_wp'@'127.0.0.1';
CREATE USER 'acme_shop'@'localhost' IDENTIFIED WITH 'caching_sha2_password' AS '$A$005$abc';
GRANT SELECT, INSERT ON ` + "`acme\\_shop`" + `.* TO 'acme_shop'@'localhost';
CREATE USER 'acme_blog'@'localhost' IDENTIFIED WITH 'mysql_native_password' AS '*BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB';
`

func files() Files {
	return Files{
		Userdata: map[string]string{
			"main": mainYAML,
			"acme.example.com": `---
documentroot: /home/acme/public_html
homedir: /home/acme
phpversion: ea-php81
serveralias: www.acme.example.com mail.acme.example.com
servername: acme.example.com
user: acme
`,
			"shop.acme.example.com": "documentroot: /home/acme/shop.example.net\nphpversion: ea-php83\nserveralias: www.shop.acme.example.com\n",
			"blog.acme.example.com": "documentroot: /home/acme/public_html/blog\nserveralias: www.blog.acme.example.com\n",
		},
		Grants:    grants,
		Dumps:     []string{"acme_wp", "acme_shop", "acme-bad"},
		Mailboxes: 3,
	}
}

func TestParse(t *testing.T) {
	a, err := Parse(files())
	if err != nil {
		t.Fatal(err)
	}
	if a.User != "acme" || a.Home != "/home/acme" || a.MainDomain != "acme.example.com" || a.Mailboxes != 3 {
		t.Errorf("account %+v", a)
	}
	got := map[string]Domain{}
	for _, d := range a.Domains {
		got[d.Name] = d
	}
	if m := got["acme.example.com"]; m.DocRoot != "public_html" || m.PHPVersion != "8.1" || m.Kind != "main" ||
		strings.Join(m.Aliases, ",") != "www.acme.example.com,acme.example.org" {
		t.Errorf("main %+v", m)
	}
	if s := got["shop.example.net"]; s.DocRoot != "shop.example.net" || s.PHPVersion != "8.3" || s.Kind != "addon" {
		t.Errorf("addon %+v", s)
	}
	if _, ok := got["shop.acme.example.com"]; ok {
		t.Error("the sub domain that only holds the addon became a site of its own")
	}
	if b := got["blog.acme.example.com"]; b.DocRoot != "public_html/blog" || b.Kind != "sub" {
		t.Errorf("sub %+v", b)
	}
	if strings.Join(a.Databases, ",") != "acme_shop,acme_wp" {
		t.Errorf("databases %v (a bad name must be left out)", a.Databases)
	}
	users := map[string]DBUser{}
	for _, u := range a.DBUsers {
		users[u.Name] = u
	}
	if wp := users["acme_wp"]; wp.Hash != "*2470C0C06DEE42FD1618BB99005ADCA2EC9D1E19" || strings.Join(wp.Databases, ",") != "acme_wp" || wp.NeedsPass {
		t.Errorf("acme_wp %+v", wp)
	}
	if shop := users["acme_shop"]; shop.Hash != "" || !shop.NeedsPass || strings.Join(shop.Databases, ",") != "acme_shop" {
		t.Errorf("a MySQL 8 user's password can't come over to MariaDB: %+v", shop)
	}
	if blog := users["acme_blog"]; blog.Hash != "*BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB" {
		t.Errorf("acme_blog %+v", blog)
	}
	if acme := users["acme"]; len(acme.Databases) != 0 {
		t.Errorf("a wildcard grant became a database: %+v", acme)
	}
}

func TestParseRefuses(t *testing.T) {
	if _, err := Parse(Files{Userdata: map[string]string{}}); err == nil {
		t.Error("a backup without userdata/main was accepted")
	}
	f := files()
	f.Userdata["blog.acme.example.com"] = "documentroot: /etc\n"
	a, _ := Parse(f)
	for _, d := range a.Domains {
		if d.Name == "blog.acme.example.com" {
			t.Errorf("a folder outside the home was accepted: %+v", d)
		}
	}
	if len(a.Skipped) == 0 {
		t.Error("the skipped domain wasn't reported")
	}
	f.Userdata["blog.acme.example.com"] = "documentroot: /home/acme/../../etc\n"
	a, _ = Parse(f)
	for _, d := range a.Domains {
		if strings.Contains(d.DocRoot, "..") || d.DocRoot == "etc" {
			t.Errorf("a folder escaping the home was accepted: %+v", d)
		}
	}
}

func TestPHPVersion(t *testing.T) {
	for in, want := range map[string]string{"ea-php81": "8.1", "ea-php74": "7.4", "alt-php83": "8.3", "inherit": "", "": ""} {
		if got := PHPVersion(in); got != want {
			t.Errorf("PHPVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWordPressDB(t *testing.T) {
	cfg := "<?php\ndefine( 'DB_NAME', 'acme_wp' );\ndefine('DB_USER', \"acme_wp\");"
	if got := WordPressDB(cfg); got != "acme_wp" {
		t.Errorf("got %q", got)
	}
	if WordPressDB("<?php echo 1;") != "" {
		t.Error("found a database where there's none")
	}
}

func TestParseMail(t *testing.T) {
	sha512 := "$6$rounds=5000$saltsalt$" + strings.Repeat("a", 86)
	m := MailFiles{
		Passwd: "info:x:1001:1001::/home/acme/mail/acme.example.com/info:/bin/false\nOld:x:1001:1001::/home/acme/mail/acme.example.com/old:/bin/false\nbad name:x:1::/x:/bin/false\n",
		Shadow: "info:" + sha512 + ":19000::::::\nold:$1$abcdefgh$" + strings.Repeat("b", 22) + ":19000::::::\n",
		Quota:  "info:262144000\nold:0\n",
		VA: "info@acme.example.com: info@acme.example.com\nsales@acme.example.com: info@acme.example.com, \"boss@gmail.com\"\n" +
			"*: :fail: No such address\nnoreply@acme.example.com: :blackhole:\nbot@acme.example.com: |/home/acme/bot.php\nother@elsewhere.com: x@gmail.com\n",
	}
	accts, fwds := ParseMail("Acme.example.com", m)
	if len(accts) != 2 {
		t.Fatalf("accounts: %+v", accts)
	}
	if accts[0].Address != "info@acme.example.com" || accts[0].Hash != "{SHA512-CRYPT}"+sha512 || accts[0].QuotaMB != 250 || accts[0].NeedsPass {
		t.Errorf("info: %+v", accts[0])
	}
	if accts[1].Address != "old@acme.example.com" || accts[1].Hash != "" || !accts[1].NeedsPass || accts[1].QuotaMB != 0 {
		t.Errorf("an MD5-CRYPT account needs a new password: %+v", accts[1])
	}
	if len(fwds) != 1 || fwds[0].Address != "sales@acme.example.com" || strings.Join(fwds[0].To, ",") != "info@acme.example.com,boss@gmail.com" {
		t.Errorf("forwarders: %+v (a self-forward, catch-all, refusal, pipe and another domain's are left out)", fwds)
	}
	if a, _ := ParseMail("acme.example.com", MailFiles{Passwd: "x:x\n", Shadow: "x:" + sha512 + ":0:root:x\n"}); len(a) != 1 || a[0].Hash != "{SHA512-CRYPT}"+sha512 {
		t.Errorf("only the hash field is taken: %+v", a)
	}
	if a, _ := ParseMail("acme.example.com", MailFiles{Passwd: "x:x\n", Shadow: "x:$6$a:b$c\n"}); len(a) != 1 || a[0].Hash != "" {
		t.Errorf("a hash with odd characters must not come over: %+v", a)
	}
	acct, err := Parse(Files{Userdata: map[string]string{"main": "main_domain: acme.example.com\n"}, Mail: map[string]MailFiles{"acme.example.com": m}})
	if err != nil || acct.Mailboxes != 2 || len(acct.MailAccounts) != 2 || len(acct.Forwards) != 1 {
		t.Errorf("Parse: %v %+v", err, acct)
	}
}
