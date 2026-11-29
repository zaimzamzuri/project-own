package helper

import (
	"strings"
	"testing"
)

func TestParseLynisReport(t *testing.T) {
	report := `# Lynis Report
report_version_major=1
lynis_version=3.0.9
report_datetime_start=2026-11-29 21:50:01
os=Linux
warning[]=PKGS-7392|Found one or more vulnerable packages.|-|-|
suggestion[]=SSH-7408|Consider hardening SSH configuration|AllowTcpForwarding (set YES to NO)|-|
suggestion[]=BOOT-5122|Set a password on GRUB boot loader to prevent altering boot configuration (e.g. boot in single user mode without password)|-|-|
suggestion[]=FILE-6310|To decrease the impact of a full /home file system, place /home on a separate partition|-|-|
hardening_index=64
report_datetime_end=2026-11-29 21:51:40
`
	a := parseLynisReport(strings.NewReader(report))
	if a == nil {
		t.Fatal("no audit")
	}
	if a.Score != 64 || a.Version != "3.0.9" || a.Finished != "2026-11-29 21:51:40" {
		t.Errorf("score %d version %q finished %q", a.Score, a.Version, a.Finished)
	}
	if len(a.Warnings) != 1 || a.Warnings[0].ID != "PKGS-7392" || a.Warnings[0].Detail != "" {
		t.Errorf("warnings %+v", a.Warnings)
	}
	if len(a.Suggestions) != 3 || a.Suggestions[0].Detail != "AllowTcpForwarding (set YES to NO)" {
		t.Errorf("suggestions %+v", a.Suggestions)
	}
	// a report Lynis didn't finish has no score
	if parseLynisReport(strings.NewReader("lynis_version=3.0.9\n")) != nil {
		t.Error("an unfinished report counted")
	}
}

func TestParseClamscan(t *testing.T) {
	out := `/srv/own/sites/blog.example.com/public/wp-content/uploads/x.php: Php.Webshell.Generic-1234 FOUND
/srv/own/sites/shop.example.com/public/a b: c.php: Win.Test.EICAR_HDB-1 FOUND

----------- SCAN SUMMARY -----------
Known viruses: 8712345
Engine version: 1.4.3
Scanned directories: 120
Scanned files: 4321
Infected files: 2
Data scanned: 210.12 MB
Time: 61.500 sec (1 m 1 s)
`
	res := parseClamscan(out)
	if res.Files != 4321 || len(res.Found) != 2 {
		t.Fatalf("got %+v", res)
	}
	if res.Found[0].Signature != "Php.Webshell.Generic-1234" || res.Found[1].Path != "/srv/own/sites/shop.example.com/public/a b: c.php" {
		t.Errorf("found %+v", res.Found)
	}
	if clean := parseClamscan("Scanned files: 10\nInfected files: 0\n"); clean.Files != 10 || len(clean.Found) != 0 {
		t.Errorf("clean scan %+v", clean)
	}
}
