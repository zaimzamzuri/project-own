package helper

import "testing"

func TestPublishedPorts(t *testing.T) {
	raw := `[{"Name":"/own-abc-web-1","Config":{"Labels":{"com.docker.compose.project":"own-abc"}},"NetworkSettings":{"Ports":{"3001/tcp":[{"HostIp":"127.0.0.1","HostPort":"20000"}]}}},
	{"Name":"/mine","Config":{"Labels":{}},"NetworkSettings":{"Ports":{"80/tcp":[{"HostIp":"0.0.0.0","HostPort":"8080"},{"HostIp":"::","HostPort":"8080"}],"443/tcp":null,"53/udp":[{"HostIp":"","HostPort":"5353"}]}}}]`
	got := publishedPorts([]byte(raw))
	if len(got) != 4 {
		t.Fatalf("got %+v", got)
	}
	if got[0].Container != "mine" || got[0].Port != 5353 || got[0].Proto != "udp" || got[0].HostIP != "0.0.0.0" {
		t.Errorf("first = %+v", got[0])
	}
	if got[3].Container != "own-abc-web-1" || got[3].Project != "own-abc" || got[3].HostIP != "127.0.0.1" || got[3].Inside != "3001/tcp" {
		t.Errorf("last = %+v", got[3])
	}
	if publishedPorts([]byte("not json")) != nil {
		t.Error("nonsense read as ports")
	}
}
