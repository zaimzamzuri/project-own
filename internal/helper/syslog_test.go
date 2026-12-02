package helper

import (
	"strings"
	"testing"
)

func TestSyslogConfig(t *testing.T) {
	c := SyslogConfig{Host: "Logs.Example.com", Protocol: "tls"}
	if err := c.Check(); err != nil || c.Port != 6514 || c.What != "all" || c.Host != "logs.example.com" {
		t.Fatalf("%+v %v", c, err)
	}
	conf := c.rsyslogConf()
	for _, want := range []string{`target="logs.example.com" port="6514" protocol="tcp"`,
		`StreamDriver="gtls"`, `StreamDriverPermittedPeers="logs.example.com"`, `StreamDriver.CAFile="/etc/ssl/certs/ca-certificates.crt"`, `queue.saveOnShutdown="on"`} {
		if !strings.Contains(conf, want) {
			t.Errorf("lacks %s:\n%s", want, conf)
		}
	}
	// security only, UDP, the system's rsyslog already reading the journal
	u := SyslogConfig{Host: "10.0.0.5", Protocol: "udp", What: "security"}
	if err := u.Check(); err != nil || u.Port != 514 {
		t.Fatal(err)
	}
	conf = u.rsyslogConf()
	if strings.Contains(conf, "imjournal") || strings.Contains(conf, "gtls") || !strings.Contains(conf, `$programname == "own"`) || !strings.Contains(conf, `protocol="udp"`) {
		t.Errorf("udp, security only:\n%s", conf)
	}
	for _, bad := range []SyslogConfig{
		{Host: "logs.example.com\n*.* /etc/shadow", Protocol: "tcp"},
		{Host: `x" target="y`, Protocol: "tcp"},
		{Host: "logs.example.com", Protocol: "smtp"},
		{Host: "logs.example.com", Protocol: "tcp", Port: 70000},
		{Host: "logs.example.com", Protocol: "tcp", What: "some"},
		{Host: "logs.example.com", Protocol: "tcp", CA: "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----"},
		{Host: "logs.example.com", Protocol: "tls", CA: "not a certificate"},
	} {
		if bad.Check() == nil {
			t.Errorf("%+v passed", bad)
		}
	}
}
