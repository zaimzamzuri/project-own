package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestStoreRoundTripAndRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file missing or not 0600: %v %v", fi, err)
	}
	err = s.Update(func(st *State) error {
		st.Users = append(st.Users, &User{ID: "u1", Username: "admin", Role: RoleOwner})
		st.Sites = append(st.Sites, &Site{ID: "s1", Domain: "shop.example.com", Aliases: []string{"www.shop.example.com"}})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// a failing update leaves nothing behind
	_ = s.Update(func(st *State) error {
		st.Users = nil
		return errors.New("nope")
	})
	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s2.View(func(st *State) {
		if st.UserByName("admin") == nil || st.Owners() != 1 {
			t.Error("user lost after reload")
		}
		if st.SiteByDomain("www.shop.example.com") == nil {
			t.Error("alias lookup failed")
		}
	})
	s.View(func(st *State) {
		if len(st.Users) != 1 {
			t.Error("failed update was not rolled back in memory")
		}
	})
}

func TestAudit(t *testing.T) {
	a := NewAudit(filepath.Join(t.TempDir(), "audit.log"))
	for i := 0; i < 30; i++ {
		a.Add(Entry{Actor: "admin", Action: "site.create", Target: string(rune('a' + i%26)), OK: true})
	}
	r := a.Recent(5)
	if len(r) != 5 || r[0].Target != string(rune('a'+29%26)) {
		t.Fatalf("recent = %+v", r)
	}
}

func TestLevels(t *testing.T) {
	if !(LevelManage.Rank() > LevelDeploy.Rank() && LevelDeploy.Rank() > LevelView.Rank()) || Level("x").Valid() {
		t.Error("level ranks")
	}
}
