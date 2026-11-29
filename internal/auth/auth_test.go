package auth

import (
	"strings"
	"testing"
	"time"
)

func TestPassword(t *testing.T) {
	h, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("unexpected hash format %q", h)
	}
	if ok, _ := CheckPassword(h, "correct horse battery staple"); !ok {
		t.Error("right password refused")
	}
	if ok, _ := CheckPassword(h, "correct horse battery stapl"); ok {
		t.Error("wrong password accepted")
	}
	h2, _ := HashPassword("correct horse battery staple")
	if h == h2 {
		t.Error("two hashes of the same password are equal: salt missing")
	}
}

// RFC 6238 appendix B test vector for SHA-1 (secret "12345678901234567890").
func TestTOTPVector(t *testing.T) {
	secret := b32.EncodeToString([]byte("12345678901234567890"))
	cases := map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 2000000000: "279037"}
	for ts, want := range cases {
		got, err := TOTPCode(secret, time.Unix(ts, 0))
		if err != nil || got != want {
			t.Errorf("TOTP at %d = %s, want %s (%v)", ts, got, want, err)
		}
	}
}

func TestCheckTOTP(t *testing.T) {
	s := NewTOTPSecret()
	now := time.Unix(1_800_000_000, 0)
	code, _ := TOTPCode(s, now.Add(-30*time.Second))
	if ok, step := CheckTOTP(s, code, now); !ok || step != now.Unix()/30-1 {
		t.Error("previous-step code refused")
	}
	code, _ = TOTPCode(s, now.Add(-90*time.Second))
	if ok, _ := CheckTOTP(s, code, now); ok {
		t.Error("stale code accepted")
	}
	if ok, _ := CheckTOTP(s, "12345", now); ok {
		t.Error("short code accepted")
	}
	if !strings.HasPrefix(TOTPURI("Project OWN", "admin", s), "otpauth://totp/Project%20OWN:admin?") {
		t.Error("bad otpauth URI")
	}
}

func TestToken(t *testing.T) {
	full, id, hash := NewToken()
	gotID, secret, err := ParseToken(full)
	if err != nil || gotID != id || !SameHash(HashSecret(secret), hash) {
		t.Fatal("token round trip failed")
	}
	for _, bad := range []string{"", "own_", "own_abc", "own_abc_", "xyz_abc_def"} {
		if _, _, err := ParseToken(bad); err == nil {
			t.Errorf("ParseToken(%q) accepted", bad)
		}
	}
}
