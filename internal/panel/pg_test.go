package panel

import (
	"encoding/json"
	"strings"
	"testing"
)

// lastArgs decodes the arguments the helper was last given for an action.
func (f *fakeHelper) lastArgs(t *testing.T, action string) map[string]any {
	t.Helper()
	f.mu.Lock()
	raw := f.args[action]
	f.mu.Unlock()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s: %v (%s)", action, err, raw)
	}
	return m
}

func TestPostgreSQLDatabases(t *testing.T) {
	s, fh, _, owner := setup(t)

	// A Rails app with a PostgreSQL database: PostgreSQL is installed first,
	// and the details come back with the address apps read.
	out := owner.must("POST", "/api/sites", map[string]any{"domain": "rails.example.com", "kind": "ruby", "start": "bin/rails server",
		"database": true, "databaseEngine": "postgresql"}, 200)
	j := waitJob(t, owner, out["job"].(string))
	siteID := out["siteId"].(string)
	db := j["result"].(map[string]any)["database"].(map[string]any)
	name := db["name"].(string)
	if db["engine"] != "postgresql" || db["port"] != "5432" || db["host"] != "127.0.0.1" ||
		db["url"] != "postgresql://"+name+":"+db["password"].(string)+"@127.0.0.1:5432/"+name {
		t.Fatalf("database result = %v", db)
	}
	if a := fh.lastArgs(t, "db.create"); a["engine"] != "postgresql" {
		t.Errorf("db.create args = %v", a)
	}
	if a := fh.lastArgs(t, "pkg.install"); !strings.Contains(string(mustJSON(a["names"])), "postgresql") {
		t.Errorf("PostgreSQL wasn't installed first: %v", a)
	}

	// The list says which engine each database is.
	list := owner.must("GET", "/api/databases", nil, 200)["list"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["engine"] != "postgresql" {
		t.Fatalf("databases = %v", list)
	}

	// Names PostgreSQL keeps, and unknown engines, are refused.
	owner.must("POST", "/api/databases", map[string]any{"name": "pg_stuff", "engine": "postgresql"}, 400)
	owner.must("POST", "/api/databases", map[string]any{"name": "template1", "engine": "postgresql"}, 400)
	owner.must("POST", "/api/databases", map[string]any{"name": "reports", "engine": "oracle"}, 400)
	r := owner.must("POST", "/api/databases", map[string]any{"name": "reports", "engine": "postgres", "siteId": siteID}, 200)
	if r["engine"] != "postgresql" || !strings.HasPrefix(r["url"].(string), "postgresql://reports:") {
		t.Fatalf("create = %v", r)
	}
	// MariaDB stays the default.
	m := owner.must("POST", "/api/databases", map[string]any{"name": "shop", "siteId": siteID}, 200)
	if m["engine"] != "mariadb" || m["port"] != "3306" || fh.lastArgs(t, "db.create")["engine"] != "mariadb" {
		t.Fatalf("create = %v", m)
	}

	// Backups take each database with its own engine's tools.
	out = owner.must("POST", "/api/sites/"+siteID+"/backups", map[string]any{}, 200)
	waitJob(t, owner, out["job"].(string))
	a := fh.lastArgs(t, "backup.run")
	if mustJSON(a["pgDatabases"]) != `["`+name+`","reports"]` || mustJSON(a["databases"]) != `["shop"]` {
		t.Errorf("backup.run args = %v", a)
	}

	// A new password, and deleting, go to PostgreSQL too.
	p := owner.must("POST", "/api/databases/reports/password", map[string]any{}, 200)
	if fh.lastArgs(t, "db.password")["engine"] != "postgresql" || !strings.HasPrefix(p["url"].(string), "postgresql://reports:") {
		t.Errorf("password = %v", p)
	}
	if why := s.stillNeeded("postgresql"); why == "" {
		t.Error("PostgreSQL could be removed while it has databases")
	}
	owner.must("DELETE", "/api/databases/reports", nil, 200)
	if fh.lastArgs(t, "db.drop")["engine"] != "postgresql" {
		t.Errorf("db.drop args = %v", fh.lastArgs(t, "db.drop"))
	}
}

func TestDBNameNeverReserved(t *testing.T) {
	for _, d := range []string{"pg.example.com", "pg-admin.example.com", "postgres.example.com", "mysql.example.com"} {
		if n := dbNameFor(d); reservedDBName(n) {
			t.Errorf("%s gets %s, a name the database server keeps", d, n)
		}
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
