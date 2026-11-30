package apps

// Your own Docker apps: a compose file you paste, or one from the community
// catalogue. Unlike the catalogue's apps, nobody at Project OWN has looked
// at them, so before one runs the helper has Docker Compose expand it
// (docker compose config --format json) and CheckCompose holds the result to
// what an app needs and nothing more:
//
//   - images only (nothing built on the server);
//   - no privileged mode, added capabilities, devices, host network, host
//     process or IPC namespaces, other runtimes or relaxed security profiles;
//   - folders mounted from the server only from inside the app's own folder
//     (so never /, /etc or the Docker socket), and no volume drivers that
//     could reach elsewhere;
//   - no ports of its own: Project OWN publishes the one web port you name on
//     127.0.0.1, behind the app's site with HTTPS, like any catalogue app.
//
// What passes is written out as the app's compose file (JSON is valid YAML).

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// CustomSpec is a custom app: its compose file and where its site goes.
type CustomSpec struct {
	Title   string `json:"title"`
	Compose string `json:"compose"`          // as the owner gave it
	Service string `json:"service"`          // the service serving the web page
	Port    int    `json:"port"`             // its port inside the container
	Source  string `json:"source,omitempty"` // "community:NAME" for the community catalogue
	// Folders are folders inside the app's own folder to make first, and
	// the user ID to give them, for images that don't run as root.
	Folders map[string]int `json:"folders,omitempty"`
}

var (
	serviceNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)
	titleRe       = regexp.MustCompile(`^[\p{L}\p{N} .,:;!?'&()+/_-]{1,60}$`)
)

// Check validates a spec's own fields; the compose file is checked by
// CheckCompose once Docker Compose has expanded it.
func (c CustomSpec) Check() error {
	if !titleRe.MatchString(c.Title) {
		return fmt.Errorf("give the app a name: letters, digits, spaces and simple punctuation, up to 60")
	}
	if !serviceNameRe.MatchString(c.Service) {
		return fmt.Errorf("name the service that serves the web page, as in the compose file")
	}
	if c.Port < 1 || c.Port > 65535 {
		return fmt.Errorf("give the web port inside the container, such as 80 or 8080")
	}
	if strings.TrimSpace(c.Compose) == "" || len(c.Compose) > 64<<10 {
		return fmt.Errorf("paste a compose file (64 KB at most)")
	}
	if len(c.Folders) > 20 {
		return fmt.Errorf("at most 20 folders")
	}
	for name, uid := range c.Folders {
		if !folderRe.MatchString(name) || uid < 0 || uid > 65535 {
			return fmt.Errorf("folder %q: a plain name inside the app's folder, and a user ID from 0 to 65535", name)
		}
	}
	return nil
}

var folderRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,40}$`)

// Keys a service may have. Anything else is refused, so a key Docker adds
// later is refused until someone has looked at it.
var allowedServiceKeys = map[string]bool{
	"image": true, "command": true, "entrypoint": true, "environment": true, "restart": true,
	"volumes": true, "depends_on": true, "healthcheck": true, "user": true, "working_dir": true,
	"labels": true, "networks": true, "tmpfs": true, "stop_grace_period": true, "stop_signal": true,
	"ulimits": true, "logging": true, "mem_limit": true, "mem_reservation": true, "memswap_limit": true,
	"cpus": true, "cpu_shares": true, "shm_size": true, "hostname": true, "init": true, "read_only": true,
	"cap_drop": true, "security_opt": true, "deploy": true, "extra_hosts": true, "dns": true,
	"platform": true, "pull_policy": true, "tty": true, "stdin_open": true, "expose": true,
	"container_name": true, "ports": true, "env_file": true, "domainname": true, "pids_limit": true,
	"oom_score_adj": false, "scale": true, "attach": true, "dns_search": true, "mac_address": false,
}

// CheckCompose holds an expanded compose file (docker compose config
// --format json) to what an app may do, and returns it ready to write: its
// own ports removed, the web service's port published on 127.0.0.1:hostPort,
// and its name and container names left to Project OWN. appDir is the app's
// folder; bind mounts must come from inside it.
func CheckCompose(expanded []byte, spec CustomSpec, appDir string, hostPort int) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(expanded, &doc); err != nil {
		return nil, fmt.Errorf("the compose file couldn't be read: %v", err)
	}
	services, _ := doc["services"].(map[string]any)
	if len(services) == 0 {
		return nil, fmt.Errorf("the compose file has no services")
	}
	if len(services) > 10 {
		return nil, fmt.Errorf("at most 10 services")
	}
	if _, ok := services[spec.Service]; !ok {
		return nil, fmt.Errorf("there's no service %q in the compose file", spec.Service)
	}
	names := make([]string, 0, len(services))
	for n := range services {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		svc, ok := services[n].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("service %s isn't a service", n)
		}
		if err := checkService(n, svc, appDir); err != nil {
			return nil, fmt.Errorf("service %s: %v", n, err)
		}
		delete(svc, "ports")
		delete(svc, "container_name")
		if n == spec.Service {
			svc["ports"] = []any{map[string]any{"target": spec.Port, "published": fmt.Sprint(hostPort), "host_ip": "127.0.0.1", "protocol": "tcp"}}
		}
	}
	for top := range doc {
		switch top {
		case "name", "services", "networks", "volumes":
		default:
			return nil, fmt.Errorf("%s at the top of the compose file isn't allowed (only services, networks and volumes)", top)
		}
	}
	if nets, ok := doc["networks"].(map[string]any); ok {
		for n, v := range nets {
			if m, ok := v.(map[string]any); ok {
				if ext, _ := m["external"].(bool); ext {
					return nil, fmt.Errorf("network %s is external: an app keeps to networks of its own", n)
				}
				if d, _ := m["driver"].(string); d != "" && d != "bridge" {
					return nil, fmt.Errorf("network %s uses driver %s: only bridge", n, d)
				}
				delete(m, "name") // Compose names it after the app
			}
		}
	}
	if vols, ok := doc["volumes"].(map[string]any); ok {
		for n, v := range vols {
			if m, ok := v.(map[string]any); ok {
				if ext, _ := m["external"].(bool); ext {
					return nil, fmt.Errorf("volume %s is external: an app keeps to volumes of its own", n)
				}
				if d, _ := m["driver"].(string); d != "" && d != "local" {
					return nil, fmt.Errorf("volume %s uses driver %s: only local", n, d)
				}
				if opts, _ := m["driver_opts"].(map[string]any); len(opts) > 0 {
					return nil, fmt.Errorf("volume %s has driver options, which could reach outside the app", n)
				}
				delete(m, "name")
			}
		}
	}
	delete(doc, "name")
	// Compose writes a $ that's meant literally as $$, so its expanded file
	// runs as it reads.
	return json.MarshalIndent(doc, "", "  ")
}

func checkService(name string, svc map[string]any, appDir string) error {
	for k := range svc {
		if !allowedServiceKeys[k] {
			return fmt.Errorf("%s isn't allowed", k)
		}
	}
	if img, _ := svc["image"].(string); img == "" {
		return fmt.Errorf("it needs an image (nothing is built on the server)")
	}
	if p, _ := svc["privileged"].(bool); p {
		return fmt.Errorf("privileged isn't allowed")
	}
	if opts, ok := svc["security_opt"].([]any); ok {
		for _, o := range opts {
			if s, _ := o.(string); s != "no-new-privileges:true" && s != "no-new-privileges" {
				return fmt.Errorf("security_opt %v isn't allowed (only no-new-privileges)", o)
			}
		}
	}
	if nets, ok := svc["networks"].(map[string]any); ok {
		for n := range nets {
			if n == "host" {
				return fmt.Errorf("the host network isn't allowed")
			}
		}
	}
	if vols, ok := svc["volumes"].([]any); ok {
		for _, v := range vols {
			m, ok := v.(map[string]any)
			if !ok {
				return fmt.Errorf("a volume couldn't be read")
			}
			switch t, _ := m["type"].(string); t {
			case "volume", "tmpfs":
			case "bind":
				src, _ := m["source"].(string)
				if !inside(src, appDir) {
					return fmt.Errorf("it mounts %s from the server: only folders inside the app's own folder can be mounted (such as ./data)", src)
				}
			default:
				return fmt.Errorf("volume type %q isn't allowed", t)
			}
		}
	}
	if files, ok := svc["env_file"].([]any); ok {
		for _, f := range files {
			path := ""
			switch x := f.(type) {
			case string:
				path = x
			case map[string]any:
				path, _ = x["path"].(string)
			}
			if !inside(path, appDir) {
				return fmt.Errorf("env_file %s is outside the app's folder", path)
			}
		}
	}
	return nil
}

// inside says whether path is appDir or below it, with no way out.
func inside(path, appDir string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	rel, err := filepath.Rel(appDir, filepath.Clean(path))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// CustomApp makes an App for a custom one, so it lists, updates, backs up
// and is removed like a catalogue app. Its compose file was checked when it
// was installed; this one is the checked file, to write again as it was.
func CustomApp(spec CustomSpec, checked string) *App {
	return &App{
		Name: "custom", Title: spec.Title, Category: "Your apps", Version: "custom",
		Purpose: "Your own Docker app.", After: "Give the site a free certificate, then open it.",
		compose: checked, custom: true, Folders: spec.Folders,
	}
}

// Custom says whether the app is one of yours rather than the catalogue's.
func (a *App) Custom() bool { return a.custom }
