package panel

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMirror(t *testing.T) {
	s, _, ts, owner := setup(t)
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "kept.example.com", "kind": "static"}, 200)
	waitJob(t, owner, out["job"].(string))
	id := out["siteId"].(string)
	// a backup store as restic lays it out, with a lock and a stray file that aren't served
	root := t.TempDir()
	old := mirrorRoot
	mirrorRoot = root
	defer func() { mirrorRoot = old }()
	pack := strings.Repeat("ab", 32)
	for name, body := range map[string]string{
		"config": "cfg", "keys/" + strings.Repeat("1", 64): "key", "index/" + strings.Repeat("2", 64): "idx",
		"snapshots/" + strings.Repeat("3", 64): "snap", "data/ab/" + pack: "0123456789", "locks/" + strings.Repeat("4", 64): "lock", "notes.txt": "x",
	} {
		p := filepath.Join(root, id, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o600)
	}
	r := owner.must("GET", "/api/mirror", nil, 200)
	if st := r["stores"].([]any); len(st) != 1 || st[0].(map[string]any)["id"] != id || st[0].(map[string]any)["label"] != "kept.example.com" {
		t.Fatalf("stores = %v", r)
	}
	f := owner.must("GET", "/api/mirror/"+id+"/files", nil, 200)
	files := f["files"].([]any)
	if len(files) != 5 || strings.Contains(mustJSON(files), "locks/") || strings.Contains(mustJSON(files), "notes.txt") {
		t.Errorf("files = %v", files)
	}
	get := func(path, rng string) (int, string) {
		req, _ := http.NewRequest("GET", ts.URL+"/api/mirror/"+id+"/file?path="+path, nil)
		if rng != "" {
			req.Header.Set("Range", rng)
		}
		resp, err := owner.hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := get("data/ab/"+pack, ""); code != 200 || body != "0123456789" {
		t.Errorf("file: %d %q", code, body)
	}
	if code, body := get("data/ab/"+pack, "bytes=4-"); code != 206 || body != "456789" {
		t.Errorf("the rest of it: %d %q", code, body)
	}
	for _, bad := range []string{"locks/" + strings.Repeat("4", 64), "notes.txt", "../../etc/passwd", "data/ab/../../config"} {
		if code, _ := get(bad, ""); code != 400 {
			t.Errorf("%s: %d", bad, code)
		}
	}
	owner.must("GET", "/api/mirror/nosuchsite00/files", nil, 404)
	// a member can't fetch backups
	owner.must("POST", "/api/users", map[string]any{"username": "helper", "password": "helper password 123", "role": "member",
		"sites": map[string]string{id: "manage"}}, 200)
	mem := newClient(t, ts.URL)
	o := mem.must("POST", "/api/login", map[string]string{"username": "helper", "password": "helper password 123"}, 200)
	mem.csrf = o["csrf"].(string)
	mem.must("GET", "/api/mirror", nil, 403)
	mem.must("GET", "/api/mirror/"+id+"/files", nil, 403)
	_ = s
}

// With no offsite copies, a site comes back only from a backup store put on
// the server (copied back from a PC).
func TestRecoverFromLocalStore(t *testing.T) {
	_, fh, _, owner := setup(t)
	kit := map[string]any{"kind": kitKind, "version": 1, "sites": []any{map[string]any{"id": "pccopy12345a", "domain": "home.example.com", "kind": "static",
		"key": "k3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3yk3y"}}}
	owner.must("POST", "/api/backups/recover", map[string]any{"kit": kit, "sites": []string{"pccopy12345a"}}, 409)
	fh.mu.Lock()
	fh.local = []string{"pccopy12345a"}
	fh.mu.Unlock()
	if r := owner.must("GET", "/api/backups/offsite/sites", nil, 200); !strings.Contains(mustJSON(r["ids"]), "pccopy12345a") || r["offsite"] != false {
		t.Errorf("sites there: %v", r)
	}
	rj := owner.must("POST", "/api/backups/recover", map[string]any{"kit": kit, "sites": []string{"pccopy12345a"}}, 200)
	waitJob(t, owner, rj["job"].(string))
	if !fh.saw("backup.recover") {
		t.Error("never restored")
	}
}
