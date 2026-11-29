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
