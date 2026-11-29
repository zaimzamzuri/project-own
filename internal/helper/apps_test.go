package helper

import "testing"

func TestParseComposePS(t *testing.T) {
	lines := `{"Service":"server","State":"running","Health":"healthy"}
{"Service":"redis","State":"exited","Health":""}
`
	array := `[{"Service":"server","State":"running","Health":"healthy"},{"Service":"redis","State":"exited","Health":""}]`
	for name, out := range map[string]string{"one per line": lines, "array": array} {
		got := parseComposePS(out)
		if len(got) != 2 || got[0].Service != "server" || got[0].Health != "healthy" || got[1].State != "exited" {
			t.Errorf("%s: got %+v", name, got)
		}
	}
	for _, out := range []string{"", "no such project", "{}"} {
		if got := parseComposePS(out); len(got) != 0 {
			t.Errorf("%q: want nothing, got %+v", out, got)
		}
	}
}

func TestGameArgs(t *testing.T) {
	java := appArgs{ID: "abc123def456", Name: "minecraft-java", Port: 25565, MemoryMB: 1024}
	if _, err := java.check(); err != nil {
		t.Errorf("Minecraft on its own port 25565: %v", err)
	}
	for name, bad := range map[string]appArgs{
		"a low port":       {ID: "abc123def456", Name: "minecraft-java", Port: 80, MemoryMB: 1024},
		"too little heap":  {ID: "abc123def456", Name: "minecraft-java", Port: 25565, MemoryMB: 256},
		"a domain":         {ID: "abc123def456", Name: "minecraft-java", Port: 25565, MemoryMB: 1024, Domain: "mc.example.com"},
		"a bad option":     {ID: "abc123def456", Name: "minecraft-bedrock", Port: 19132, Options: map[string]string{"mode": "spectator"}},
		"an unknown field": {ID: "abc123def456", Name: "minecraft-bedrock", Port: 19132, Options: map[string]string{"privileged": "true"}},
	} {
		if _, err := bad.check(); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	// web apps still keep to their own range
	if _, err := (appArgs{ID: "abc123def456", Name: "vaultwarden", Port: 30001}).check(); err == nil {
		t.Error("a web app outside 20000 to 29999 was accepted")
	}
}
