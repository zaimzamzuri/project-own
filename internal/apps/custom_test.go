package apps

import (
	"encoding/json"
	"strings"
	"testing"
)

// expanded is what docker compose config --format json prints for a small
// two-service app (nginx in front of postgres), as Docker 29 writes it.
const expanded = `{
  "name": "own-abcdef123456",
  "services": {
    "db": {
      "environment": {"POSTGRES_PASSWORD": "secret"},
      "image": "postgres:16",
      "networks": {"default": null},
      "volumes": [{"type": "volume", "source": "db", "target": "/var/lib/postgresql/data", "volume": {}}]
    },
    "web": {
      "container_name": "mynginx",
      "depends_on": {"db": {"condition": "service_started", "required": true}},
      "environment": {"GREETING": "costs $$5"},
      "image": "nginx:1.27",
      "networks": {"default": null},
      "ports": [{"mode": "ingress", "target": 80, "published": "8080", "protocol": "tcp"}],
      "volumes": [
        {"type": "bind", "source": "/srv/own/apps/abcdef123456/html", "target": "/usr/share/nginx/html", "read_only": true, "bind": {"create_host_path": true}},
        {"type": "volume", "source": "data", "target": "/data", "volume": {}}
      ]
    }
  },
  "networks": {"default": {"name": "own-abcdef123456_default"}},
  "volumes": {"data": {"name": "own-abcdef123456_data"}, "db": {"name": "own-abcdef123456_db"}}
}`

const dir = "/srv/own/apps/abcdef123456"

func spec() CustomSpec {
	return CustomSpec{Title: "My site", Compose: "services: ...", Service: "web", Port: 80}
}

func TestCheckCompose(t *testing.T) {
	out, err := CheckCompose([]byte(expanded), spec(), dir, 20005)
	if err != nil {
		t.Fatal(err)
	}
	y := string(out)
	var doc map[string]map[string]map[string]any
	if err := json.Unmarshal([]byte(y), &doc); err != nil {
		t.Fatal(err)
	}
	web, db := doc["services"]["web"], doc["services"]["db"]
	ports, _ := json.Marshal(web["ports"])
	if string(ports) != `[{"host_ip":"127.0.0.1","protocol":"tcp","published":"20005","target":80}]` {
		t.Errorf("web ports = %s", ports)
	}
	if db["ports"] != nil || web["container_name"] != nil {
		t.Error("ports or a container name left for Docker to publish or clash on")
	}
	if !strings.Contains(y, `"costs $$5"`) || strings.Contains(y, "$$$") {
		t.Error("a $ that Compose wrote as $$ must stay $$ (not doubled again)")
	}
	if strings.Contains(y, "own-abcdef123456_") {
		t.Error("names left in; Compose names the networks and volumes after the app")
	}
	if a := CustomApp(spec(), y); !a.Custom() || a.Name != "custom" {
		t.Errorf("custom app = %+v", a)
	} else if c, _ := a.Compose(Install{}); string(c) != y {
		t.Error("a custom app's compose file isn't used as it was checked")
	}
}

func TestCheckComposeRefuses(t *testing.T) {
	svc := func(extra string) string {
		return `{"services": {"web": {"image": "nginx:1.27"` + extra + `}}}`
	}
	cases := map[string]string{
		"privileged":              svc(`, "privileged": true`),
		"capabilities":            svc(`, "cap_add": ["SYS_ADMIN"]`),
		"devices":                 svc(`, "devices": [{"source": "/dev/sda", "target": "/dev/sda"}]`),
		"host network":            svc(`, "network_mode": "host"`),
		"host processes":          svc(`, "pid": "host"`),
		"host IPC":                svc(`, "ipc": "host"`),
		"userns":                  svc(`, "userns_mode": "host"`),
		"another runtime":         svc(`, "runtime": "runc"`),
		"sysctls":                 svc(`, "sysctls": {"net.ipv4.ip_forward": "1"}`),
		"a build":                 `{"services": {"web": {"build": {"context": "/srv/own/apps/abcdef123456"}}}}`,
		"no image":                `{"services": {"web": {"command": "sh"}}}`,
		"the root folder":         svc(`, "volumes": [{"type": "bind", "source": "/", "target": "/host"}]`),
		"the Docker socket":       svc(`, "volumes": [{"type": "bind", "source": "/var/run/docker.sock", "target": "/var/run/docker.sock"}]`),
		"a way out of its folder": svc(`, "volumes": [{"type": "bind", "source": "/srv/own/apps/abcdef123456/../../../etc", "target": "/etc2"}]`),
		"another app's folder":    svc(`, "volumes": [{"type": "bind", "source": "/srv/own/apps/abcdef1234567", "target": "/x"}]`),
		"unconfined seccomp":      svc(`, "security_opt": ["seccomp=unconfined"]`),
		"apparmor off":            svc(`, "security_opt": ["apparmor=unconfined"]`),
		"an env file elsewhere":   svc(`, "env_file": [{"path": "/etc/shadow", "required": true}]`),
		"a cgroup parent":         svc(`, "cgroup_parent": "/"`),
		"configs":                 `{"services": {"web": {"image": "nginx:1.27"}}, "configs": {"c": {"file": "/etc/passwd"}}}`,
		"secrets":                 `{"services": {"web": {"image": "nginx:1.27"}}, "secrets": {"s": {"file": "/root/.ssh/id_ed25519"}}}`,
		"an external network":     `{"services": {"web": {"image": "nginx:1.27"}}, "networks": {"n": {"external": true}}}`,
		"a volume with options":   `{"services": {"web": {"image": "nginx:1.27"}}, "volumes": {"v": {"driver_opts": {"type": "none", "device": "/etc", "o": "bind"}}}}`,
		"another volume driver":   `{"services": {"web": {"image": "nginx:1.27"}}, "volumes": {"v": {"driver": "nfs"}}}`,
		"no web service":          `{"services": {"api": {"image": "nginx:1.27"}}}`,
	}
	for name, doc := range cases {
		if _, err := CheckCompose([]byte(doc), spec(), dir, 20005); err == nil {
			t.Errorf("%s was allowed", name)
		}
	}
	if _, err := CheckCompose([]byte(svc(`, "security_opt": ["no-new-privileges:true"], "read_only": true, "cap_drop": ["ALL"]`)), spec(), dir, 20005); err != nil {
		t.Errorf("locking an app down further was refused: %v", err)
	}
}

func TestCustomSpec(t *testing.T) {
	if err := spec().Check(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []CustomSpec{
		{Title: "", Compose: "x", Service: "web", Port: 80},
		{Title: "x\"; rm", Compose: "x", Service: "web", Port: 80},
		{Title: "ok", Compose: "x", Service: "Web Server", Port: 80},
		{Title: "ok", Compose: "x", Service: "web", Port: 0},
		{Title: "ok", Compose: " ", Service: "web", Port: 80},
		{Title: "ok", Compose: strings.Repeat("x", 70000), Service: "web", Port: 80},
		{Title: "ok", Compose: "x", Service: "web", Port: 80, Folders: map[string]int{"../etc": 0}},
		{Title: "ok", Compose: "x", Service: "web", Port: 80, Folders: map[string]int{"data/sub": 0}},
		{Title: "ok", Compose: "x", Service: "web", Port: 80, Folders: map[string]int{"data": 70000}},
	} {
		if bad.Check() == nil {
			t.Errorf("%+v was allowed", bad)
		}
	}
}
