package validate

import "testing"

func TestDomain(t *testing.T) {
	good := []string{"example.com", "shop.example.com", "a.b.c.example.co.uk", "xn--bcher-kva.example", "my-site.dev"}
	bad := []string{"", "example", "Example.com", "-bad.com", "bad-.com", "a..b.com", "1.2.3.4", "*.example.com",
		"example.com.", "exa mple.com", "example.123", "ex_ample.com", "../etc/passwd", "example.com;rm -rf /"}
	for _, d := range good {
		if err := Domain(d); err != nil {
			t.Errorf("Domain(%q) refused: %v", d, err)
		}
	}
	for _, d := range bad {
		if Domain(d) == nil {
			t.Errorf("Domain(%q) accepted", d)
		}
	}
}

func TestNames(t *testing.T) {
	if Username("admin") != nil || Username("a") == nil || Username("Admin") == nil || Username("ad min") == nil {
		t.Error("Username rules")
	}
	if DBName("shop_db") != nil || DBName("1shop") == nil || DBName("shop-db") == nil || DBName("x'; DROP") == nil {
		t.Error("DBName rules")
	}
	if PHPVersion("8.3") != nil || PHPVersion("7.4") == nil || PHPVersion("8.3; ls") == nil {
		t.Error("PHPVersion rules")
	}
	if Password("short") == nil || Password("correct horse battery") != nil {
		t.Error("Password rules")
	}
	if PackageName("lsphp83-mysql") != nil || PackageName("bad pkg") == nil || PackageName("-x") == nil {
		t.Error("PackageName rules")
	}
	if PHPPackageVersion("8.3") != "83" {
		t.Error("PHPPackageVersion")
	}
}
