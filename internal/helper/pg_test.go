package helper

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestCopyPGDump(t *testing.T) {
	in := "SET statement_timeout = 0;\nSET transaction_timeout = 0;\nSET lock_timeout = 0;\nCOPY public.t (a) FROM stdin;\nSET transaction_timeout = 0;x\n\\.\nSELECT 1;" // no newline at the end
	var out bytes.Buffer
	if err := copyPGDump(&out, strings.NewReader(in)); err != nil {
		t.Fatal(err)
	}
	// a table row that happens to read the same stays: only pg_dump's
	// opening settings are looked at
	want := "SET statement_timeout = 0;\nSET lock_timeout = 0;\nCOPY public.t (a) FROM stdin;\nSET transaction_timeout = 0;x\n\\.\nSELECT 1;"
	if out.String() != want {
		t.Errorf("got %q", out.String())
	}
}

func TestPGHbaLocalPeer(t *testing.T) {
	hba := "# comment: local all all peer\nlocal   all             postgres                                peer\nlocal   all             all                                     peer\nhost    all             all             127.0.0.1/32            scram-sha-256\n"
	got := string(localPeerRe.ReplaceAll([]byte(hba), []byte("${1}scram-sha-256")))
	if !strings.Contains(got, "local   all             postgres                                peer\n") {
		t.Error("the postgres line changed")
	}
	if !strings.Contains(got, "local   all             all                                     scram-sha-256\n") || strings.Count(got, "peer") != 2 {
		t.Errorf("got %q", got)
	}
}

func TestSCRAMHash(t *testing.T) {
	ok := "SCRAM-SHA-256$4096:c2FsdHNhbHRzYWx0$c3RvcmVka2V5c3RvcmVka2V5c3RvcmVka2V5c3RvcmVrZXk=:c2VydmVya2V5c2VydmVya2V5c2VydmVya2V5c2VydmU="
	if !scramRe.MatchString(ok) {
		t.Error("a real SCRAM hash was refused")
	}
	for _, bad := range []string{"md5abcdef", ok + "'; DROP ROLE x; --", "SCRAM-SHA-256$4096:a$b", ""} {
		if scramRe.MatchString(bad) {
			t.Errorf("%q passed", bad)
		}
	}
}

func TestSystemdTime(t *testing.T) {
	for in, want := range map[string]string{
		"Tue 2026-12-01 18:05:40 UTC": "2026-12-01T18:05:40Z",
		"@1796143540":                 "2026-12-01T16:45:40Z",
		"":                            "0001-01-01T00:00:00Z",
		"n/a":                         "0001-01-01T00:00:00Z",
	} {
		if got := systemdTime(in).Format(time.RFC3339); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}
