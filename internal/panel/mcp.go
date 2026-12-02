package panel

// The MCP server lets an AI assistant (Claude, or any app that speaks the
// Model Context Protocol) look after this server. It has no powers of its
// own: each tool is a call to the panel's own API, made with the caller's
// API token (or as root, from `sudo own mcp`), so it has exactly that
// access, and every change it makes is in the activity log, marked "via MCP".
//
// It speaks MCP's Streamable HTTP transport in its simplest form: each POST
// carries one JSON-RPC message and gets one JSON answer. `own mcp` carries
// the same messages over SSH for assistants that start a local command.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/store"
)

// jobIDRe matches the IDs jobs get (auth.RandomID).
var jobIDRe = regexp.MustCompile(`^[a-z0-9]{6,40}$`)

// mcpVersions are the protocol versions understood, newest first.
var mcpVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

const (
	mcpMaxOutput = 100 << 10        // a tool's answer is cut at this size
	mcpJobWait   = 45 * time.Second // most assistants give up on a call after a minute
)

const mcpInstructions = `Project OWN (Open Web Node) is the control panel of this server. Its tools show the server's health (run_doctor), its sites, their logs, backups and deploys, its databases and its apps.
Every tool works with the access of the API token (or root account) that connected, and each change is written to the panel's activity log.
When something is wrong, look before changing anything: run_doctor for the server, get_site and site_logs for a site. Explain what you found in plain words, and ask before using a tool that changes something.
Tools that change things are only offered when this connection allows changes. Deleting things and restoring backups are left to people, in the panel.`

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// JSON-RPC error codes.
const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcNoMethod       = -32601
	rpcInvalidParams  = -32602
)

// mcp answers MCP messages. Only API tokens and root (through the CLI
// socket) may connect: an assistant has no browser session, and refusing
// cookies keeps a web page from driving it.
func (s *Server) mcp(w http.ResponseWriter, r *http.Request) {
	p, err := s.authenticate(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if p.token == nil && p.via != "cli" {
		writeErr(w, errf(http.StatusForbidden, "AI assistants connect with an API token; make one under API tokens"))
		return
	}
	if r.Method != http.MethodPost {
		// No server-sent stream and no sessions: every answer comes back
		// with its request.
		w.Header().Set("Allow", "POST")
		writeErr(w, errf(http.StatusMethodNotAllowed, "send MCP messages with POST"))
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeErr(w, errf(http.StatusRequestEntityTooLarge, "that message is too big"))
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil || req.JSONRPC != "2.0" {
		code, msg := rpcParseError, "that isn't a JSON-RPC 2.0 message"
		if err == nil {
			code = rpcInvalidRequest
		}
		writeJSON(w, http.StatusBadRequest, rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{code, msg}})
		return
	}
	if len(req.ID) == 0 || req.Method == "" {
		// A notification (such as notifications/initialized) or an answer
		// to a request this server never makes: nothing to say back.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	result, rerr := s.mcpHandle(r, p, req)
	if rerr != nil {
		resp.Error = rerr
	} else {
		resp.Result, _ = json.Marshal(result)
	}
	writeJSON(w, http.StatusOK, resp)
}

// mcpCanChange says whether this connection may use tools that change
// things: a token unless it's read-only, and root only when `own mcp` was
// started with --allow-changes.
func mcpCanChange(r *http.Request, p *principal) bool {
	if p.token != nil {
		return !p.token.ReadOnly
	}
	return r.Header.Get("X-Own-Allow-Changes") == "yes"
}

func (s *Server) mcpHandle(r *http.Request, p *principal, req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		var a struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		json.Unmarshal(req.Params, &a)
		v := a.ProtocolVersion
		if !slices.Contains(mcpVersions, v) {
			v = mcpVersions[0]
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{}, "prompts": map[string]any{}},
			"serverInfo":      map[string]any{"name": "project-own", "title": "Project OWN (Open Web Node)", "version": s.cfg.Version},
			"instructions":    mcpInstructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		tools := []mcpTool{}
		for _, t := range s.mcpTools() {
			if t.allowed(r, p) {
				tools = append(tools, t)
			}
		}
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var a struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &a); err != nil {
			return nil, &rpcError{rpcInvalidParams, "tools/call needs a tool name and its arguments"}
		}
		i := slices.IndexFunc(s.mcpTools(), func(t mcpTool) bool { return t.Name == a.Name })
		if i < 0 {
			return nil, &rpcError{rpcInvalidParams, fmt.Sprintf("there's no tool called %q", a.Name)}
		}
		t := s.mcpTools()[i]
		if t.change && !mcpCanChange(r, p) {
			return toolText("This connection can look but not change anything, so " + t.Name + " isn't available. Ask the server's owner to do it in the panel, or to connect with a token that allows changes."), nil
		}
		c := &mcpCall{s: s, r: r, p: p}
		out, err := t.run(c, mcpArgs(a.Arguments))
		if err != nil {
			res := toolText(err.Error())
			res["isError"] = true
			return res, nil
		}
		return toolResult(out), nil
	case "prompts/list":
		return map[string]any{"prompts": mcpPrompts}, nil
	case "prompts/get":
		var a struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		json.Unmarshal(req.Params, &a)
		text, err := promptText(a.Name, a.Arguments)
		if err != nil {
			return nil, &rpcError{rpcInvalidParams, err.Error()}
		}
		return map[string]any{"messages": []any{map[string]any{"role": "user", "content": map[string]string{"type": "text", "text": text}}}}, nil
	}
	return nil, &rpcError{rpcNoMethod, "this server doesn't know " + req.Method}
}

func toolText(text string) map[string]any {
	return map[string]any{"content": []any{map[string]string{"type": "text", "text": text}}}
}

// toolResult turns a tool's answer into text, as JSON unless it's a string.
func toolResult(v any) map[string]any {
	var text string
	switch x := v.(type) {
	case string:
		text = x
	case json.RawMessage:
		var buf bytes.Buffer
		if json.Compact(&buf, x) == nil {
			text = buf.String()
		} else {
			text = string(x)
		}
	default:
		b, _ := json.Marshal(x)
		text = string(b)
	}
	if len(text) > mcpMaxOutput {
		text = text[:mcpMaxOutput] + fmt.Sprintf("\n[cut short: %d more bytes]", len(text)-mcpMaxOutput)
	}
	return toolText(text)
}

// ---- tools

type mcpTool struct {
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations mcpAnnotations `json:"annotations"`

	change bool // changes something, so needs a connection that allows it
	admin  bool // the API allows it only to owners and admins
	run    func(c *mcpCall, a mcpArgs) (any, error)
}

type mcpAnnotations struct {
	Title       string `json:"title"`
	ReadOnly    bool   `json:"readOnlyHint"`
	Destructive bool   `json:"destructiveHint"`
	Idempotent  bool   `json:"idempotentHint"`
	OpenWorld   bool   `json:"openWorldHint"`
}

// allowed: what's listed for this caller. The API checks again on use.
func (t mcpTool) allowed(r *http.Request, p *principal) bool {
	return (!t.change || mcpCanChange(r, p)) && (!t.admin || p.isAdmin())
}

type mcpArgs map[string]any

func (a mcpArgs) str(k string) string {
	switch v := a[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func (a mcpArgs) num(k string) int {
	n, _ := strconv.Atoi(a.str(k))
	return n
}

func object(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var (
	siteProp = map[string]any{"type": "string", "description": "The site's domain, such as example.com, or its ID"}
	appProp  = map[string]any{"type": "string", "description": "The app's ID, its name (such as nextcloud) or its site's domain"}
	noArgs   = object(map[string]any{})
	siteArgs = object(map[string]any{"site": siteProp}, "site")
	appArgs  = object(map[string]any{"app": appProp}, "app")
)

func look(name, title, desc string, input map[string]any, run func(*mcpCall, mcpArgs) (any, error)) mcpTool {
	return mcpTool{Name: name, Title: title, Description: desc, InputSchema: input, run: run,
		Annotations: mcpAnnotations{Title: title, ReadOnly: true, Idempotent: true}}
}

func change(name, title, desc string, input map[string]any, destructive, outside bool, run func(*mcpCall, mcpArgs) (any, error)) mcpTool {
	return mcpTool{Name: name, Title: title, Description: desc, InputSchema: input, run: run, change: true,
		Annotations: mcpAnnotations{Title: title, Destructive: destructive, OpenWorld: outside}}
}

func adminOnly(t mcpTool) mcpTool { t.admin = true; return t }

func (s *Server) mcpTools() []mcpTool {
	return []mcpTool{
		look("server_overview", "Server overview",
			"The server's name, system, uptime, CPU, memory and disk use, and Project OWN's version.",
			noArgs, func(c *mcpCall, _ mcpArgs) (any, error) { return c.get("/api/system") }),
		adminOnly(look("run_doctor", "Run Doctor",
			"Runs Doctor's checks of the whole server (DNS, certificates, disk, memory, services, backups, firewall, updates, two-factor sign-in) and returns each problem with how to fix it. Start here when something is wrong with the server.",
			noArgs, func(c *mcpCall, _ mcpArgs) (any, error) { return c.get("/api/doctor") })),
		adminOnly(look("site_usage", "What each site uses",
			"Every site's CPU (percent of one core, over the last minute and its busiest minute of the hour), memory (bytes, now and the most this hour), processes, processes stopped for going over a memory limit this hour, and its limits; busiest first. Use it to find the site slowing the server.",
			noArgs, func(c *mcpCall, _ mcpArgs) (any, error) { return c.get("/api/usage") })),
		look("list_sites", "List sites",
			"Every site you can see, with its domain, kind (php, static, node, python, proxy), PHP version, certificate and status.",
			noArgs, func(c *mcpCall, _ mcpArgs) (any, error) { return c.get("/api/sites") }),
		look("get_site", "Site details",
			"One site's settings and state: domains, kind, PHP version, folder, certificate, backups plan, deploys and app.",
			siteArgs, func(c *mcpCall, a mcpArgs) (any, error) {
				id, err := c.site(a)
				if err != nil {
					return nil, err
				}
				return c.get("/api/sites/" + id)
			}),
		look("site_logs", "Site logs",
			"The end of one of a site's logs. error: the web server's errors for the site. php: PHP errors and warnings from the site's files. access: recent visits (address, page, status code). app: the output of a Node.js or Python site's app. When a site shows an error page, read error and php first.",
			object(map[string]any{
				"site":  siteProp,
				"log":   map[string]any{"type": "string", "enum": []string{"error", "php", "access", "app"}, "description": "Which log (default error)"},
				"lines": map[string]any{"type": "integer", "minimum": 1, "maximum": 1000, "description": "How many of the last lines (default 100)"},
			}, "site"),
			func(c *mcpCall, a mcpArgs) (any, error) {
				id, err := c.site(a)
				if err != nil {
					return nil, err
				}
				q := url.Values{"log": {a.str("log")}}
				if n := a.num("lines"); n > 0 {
					q.Set("lines", strconv.Itoa(n))
				}
				return c.get("/api/sites/" + id + "/logs?" + q.Encode())
			}),
		look("list_backups", "List a site's backups",
			"A site's backups (newest first) and its backup plan.",
			siteArgs, func(c *mcpCall, a mcpArgs) (any, error) {
				id, err := c.site(a)
				if err != nil {
					return nil, err
				}
				return c.get("/api/sites/" + id + "/backups")
			}),
		look("deploy_status", "Deploy status",
			"A site's Git deploy settings, its releases (newest first) and how the last deploys went.",
			siteArgs, func(c *mcpCall, a mcpArgs) (any, error) {
				id, err := c.site(a)
				if err != nil {
					return nil, err
				}
				raw, err := c.api(http.MethodGet, "/api/sites/"+id+"/deploy", nil)
				if err != nil {
					return nil, err
				}
				var d map[string]any
				if err := json.Unmarshal(raw, &d); err != nil {
					return nil, err
				}
				delete(d, "webhookSecret") // an assistant never needs it
				return d, nil
			}),
		look("list_databases", "List databases",
			"The databases you can see, with their users and the site each belongs to.",
			noArgs, func(c *mcpCall, _ mcpArgs) (any, error) { return c.get("/api/databases") }),
		look("list_apps", "List apps",
			"The apps and game servers installed (and the catalogue of ones that could be), with their state and sites.",
			noArgs, func(c *mcpCall, _ mcpArgs) (any, error) { return c.get("/api/apps") }),
		look("mail_status", "Email",
			"Whether email is installed, the mail server's name, and each domain with email: its mailboxes (with how full they are), forwards and the DNS records it needs.",
			noArgs, func(c *mcpCall, _ mcpArgs) (any, error) { return c.get("/api/mail") }),
		look("mail_log", "Mail log",
			"What the mail servers did with mail to and from a domain (accepted, delivered, bounced, refused, sign-in failures), newest last. Start here when mail doesn't arrive.",
			object(map[string]any{"domain": map[string]any{"type": "string", "description": "A domain with email (leave out for the whole log, for admins)"}}),
			func(c *mcpCall, a mcpArgs) (any, error) {
				return c.get("/api/mail/log?" + url.Values{"domain": {strings.ToLower(a.str("domain"))}}.Encode())
			}),
		adminOnly(look("app_logs", "App logs",
			"The recent output of an installed app or game server.",
			appArgs, func(c *mcpCall, a mcpArgs) (any, error) {
				id, err := c.app(a)
				if err != nil {
					return nil, err
				}
				return c.get("/api/apps/" + id + "/logs")
			})),
		adminOnly(look("security_status", "Security status",
			"fail2ban's bans, the last security check-up (Lynis) and the last malware scan (ClamAV).",
			noArgs, func(c *mcpCall, _ mcpArgs) (any, error) { return c.get("/api/security") })),
		adminOnly(look("firewall_rules", "Firewall rules",
			"The firewall's open ports, and who may reach the panel.",
			noArgs, func(c *mcpCall, _ mcpArgs) (any, error) { return c.get("/api/firewall") })),
		adminOnly(look("recent_activity", "Recent activity",
			"The activity log, newest first: who changed what, when, from where, and whether it worked.",
			noArgs, func(c *mcpCall, _ mcpArgs) (any, error) { return c.get("/api/audit") })),
		adminOnly(look("check_email", "Check email sending",
			"Checks whether this server can send email that arrives: port 25, reverse DNS and spam blocklists. It sends no email.",
			noArgs, func(c *mcpCall, _ mcpArgs) (any, error) {
				return c.wait(c.api(http.MethodPost, "/api/doctor/mail", nil))
			})),
		look("job_status", "Job status",
			"How a longer task (a backup, deploy or certificate) is going, by the job ID another tool gave.",
			object(map[string]any{"job": map[string]any{"type": "string", "description": "The job's ID"}}, "job"),
			func(c *mcpCall, a mcpArgs) (any, error) {
				id := a.str("job")
				if !jobIDRe.MatchString(id) {
					return nil, errors.New("that isn't a job ID: use the one a tool gave")
				}
				return c.wait(json.Marshal(map[string]string{"job": id}))
			}),

		change("backup_site", "Back up a site",
			"Takes a backup of a site's files and databases now. Worth doing before changing a site.",
			siteArgs, false, false, func(c *mcpCall, a mcpArgs) (any, error) {
				id, err := c.site(a)
				if err != nil {
					return nil, err
				}
				return c.wait(c.api(http.MethodPost, "/api/sites/"+id+"/backups", nil))
			}),
		change("deploy_site", "Deploy a site",
			"Deploys the latest commit of a site's connected Git branch, running its build commands. The live site switches to it when it's built.",
			siteArgs, true, true, func(c *mcpCall, a mcpArgs) (any, error) {
				id, err := c.site(a)
				if err != nil {
					return nil, err
				}
				return c.wait(c.api(http.MethodPost, "/api/sites/"+id+"/deploy", nil))
			}),
		change("rollback_deploy", "Roll back a deploy",
			"Switches a site back to an earlier release, such as after a deploy broke it: the one before the current release, unless release names another (deploy_status lists them).",
			object(map[string]any{"site": siteProp, "release": map[string]any{"type": "string", "description": "The release to switch to (default: the one before the current one)"}}, "site"),
			true, false, func(c *mcpCall, a mcpArgs) (any, error) {
				id, err := c.site(a)
				if err != nil {
					return nil, err
				}
				rel := a.str("release")
				if rel == "" {
					raw, err := c.api(http.MethodGet, "/api/sites/"+id+"/deploy", nil)
					if err != nil {
						return nil, err
					}
					var d struct {
						Releases struct {
							Current string   `json:"current"`
							List    []string `json:"list"` // newest first
						} `json:"releases"`
					}
					json.Unmarshal(raw, &d)
					i := slices.Index(d.Releases.List, d.Releases.Current)
					if i < 0 || i+1 >= len(d.Releases.List) {
						return nil, errors.New("there's no earlier release to go back to")
					}
					rel = d.Releases.List[i+1]
				}
				return c.wait(c.api(http.MethodPost, "/api/sites/"+id+"/deploy/rollback", map[string]string{"release": rel}))
			}),
		change("restart_site_app", "Restart a site's app",
			"Restarts the Node.js or Python app of a site.",
			siteArgs, false, false, func(c *mcpCall, a mcpArgs) (any, error) {
				id, err := c.site(a)
				if err != nil {
					return nil, err
				}
				return c.wait(c.api(http.MethodPost, "/api/sites/"+id+"/app/restart", nil))
			}),
		change("issue_certificate", "Get a certificate",
			"Gets (or renews) a free Let's Encrypt certificate for a site. The site's domains must already point at this server.",
			siteArgs, false, true, func(c *mcpCall, a mcpArgs) (any, error) {
				id, err := c.site(a)
				if err != nil {
					return nil, err
				}
				return c.wait(c.api(http.MethodPost, "/api/sites/"+id+"/ssl", nil))
			}),
		adminOnly(change("backup_app", "Back up an app",
			"Takes a backup of an installed app or game server now.",
			appArgs, false, false, func(c *mcpCall, a mcpArgs) (any, error) {
				id, err := c.app(a)
				if err != nil {
					return nil, err
				}
				return c.wait(c.api(http.MethodPost, "/api/apps/"+id+"/backups", nil))
			})),
	}
}

// ---- calling the API

// mcpCall runs a tool's API calls as the MCP request's caller.
type mcpCall struct {
	s *Server
	r *http.Request
	p *principal
}

// recorder keeps an API answer in memory.
type recorder struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (w *recorder) Header() http.Header         { return w.header }
func (w *recorder) Write(b []byte) (int, error) { return w.body.Write(b) }
func (w *recorder) WriteHeader(code int)        { w.code = code }

// api calls the panel's own API with the caller's credentials, so the same
// checks and activity log apply as for any other request.
func (c *mcpCall) api(method, path string, body any) (json.RawMessage, error) {
	var rd io.Reader = http.NoBody
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	ctx := context.WithValue(c.r.Context(), keyMCP, true)
	req, err := http.NewRequestWithContext(ctx, method, path, rd)
	if err != nil {
		return nil, err
	}
	req.RemoteAddr = c.r.RemoteAddr
	if a := c.r.Header.Get("Authorization"); a != "" {
		req.Header.Set("Authorization", a)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := &recorder{header: http.Header{}, code: http.StatusOK}
	c.s.mux.ServeHTTP(rec, req)
	if rec.code >= 400 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(rec.body.Bytes(), &e) != nil || e.Error == "" {
			e.Error = http.StatusText(rec.code)
		}
		return nil, errors.New(e.Error)
	}
	return json.RawMessage(rec.body.Bytes()), nil
}

func (c *mcpCall) get(path string) (any, error) { return c.api(http.MethodGet, path, nil) }

// wait follows a job an API call started until it ends, or for a while:
// long tasks go on, and job_status follows them later.
func (c *mcpCall) wait(raw json.RawMessage, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	var started struct {
		Job string `json:"job"`
	}
	if json.Unmarshal(raw, &started) != nil || started.Job == "" {
		return raw, nil
	}
	deadline := time.Now().Add(mcpJobWait)
	for {
		raw, err := c.api(http.MethodGet, "/api/jobs/"+url.PathEscape(started.Job), nil)
		if err != nil {
			return nil, err
		}
		var j struct {
			ID     string `json:"id"`
			Title  string `json:"title"`
			Status string `json:"status"`
			Log    string `json:"log"`
			Error  string `json:"error,omitempty"`
			Result any    `json:"result,omitempty"`
		}
		json.Unmarshal(raw, &j)
		if j.Status != "running" || time.Now().After(deadline) {
			lines := strings.Split(strings.TrimRight(j.Log, "\n"), "\n")
			j.Log = strings.Join(lines[max(0, len(lines)-40):], "\n")
			if j.Status == "running" {
				return map[string]any{"job": j.ID, "title": j.Title, "status": "running", "log": j.Log,
					"note": "Still working. Check again with job_status and this job ID."}, nil
			}
			return j, nil
		}
		select {
		case <-c.r.Context().Done():
			return nil, c.r.Context().Err()
		case <-time.After(time.Second):
		}
	}
}

// site finds the site an assistant means, by ID, domain or alias (with or
// without https:// and a path). A site the caller can't see is "not found",
// as in the API.
func (c *mcpCall) site(a mcpArgs) (string, error) {
	want := strings.ToLower(a.str("site"))
	if u, err := url.Parse(want); err == nil && u.Host != "" {
		want = u.Host
	}
	want = strings.TrimSuffix(strings.TrimPrefix(want, "www."), "/")
	if want == "" {
		return "", errors.New("say which site: its domain or ID")
	}
	id := ""
	c.s.store.View(func(st *store.State) {
		for _, x := range st.Sites {
			if x.DeletedAt != nil || !c.p.can(x.ID, store.LevelView) {
				continue
			}
			if x.ID == want || x.Domain == want || x.Domain == "www."+want || slices.Contains(x.Aliases, want) || slices.Contains(x.Aliases, "www."+want) {
				id = x.ID
				return
			}
		}
	})
	if id == "" {
		return "", fmt.Errorf("there's no site %s that you can see; list_sites shows them", want)
	}
	return id, nil
}

// app finds an installed app by ID, catalogue name (when only one has it)
// or its site's domain.
func (c *mcpCall) app(a mcpArgs) (string, error) {
	want := strings.ToLower(a.str("app"))
	if want == "" {
		return "", errors.New("say which app: its ID, name or domain")
	}
	var byName []string
	id := ""
	c.s.store.View(func(st *store.State) {
		for _, x := range st.Apps {
			if x.ID == want {
				id = x.ID
				return
			}
			if x.Name == want {
				byName = append(byName, x.ID)
			}
			if site := st.SiteByID(x.SiteID); site != nil && site.Domain == want {
				id = x.ID
				return
			}
		}
	})
	switch {
	case id != "":
		return id, nil
	case len(byName) == 1:
		return byName[0], nil
	case len(byName) > 1:
		return "", fmt.Errorf("there's more than one %s; say which by its ID or domain (list_apps shows them)", want)
	}
	return "", fmt.Errorf("there's no app %s; list_apps shows them", want)
}

// ---- prompts: ready-made requests an assistant's user can pick

type mcpPrompt struct {
	Name        string      `json:"name"`
	Title       string      `json:"title"`
	Description string      `json:"description"`
	Arguments   []promptArg `json:"arguments,omitempty"`
}

type promptArg struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

var mcpPrompts = []mcpPrompt{
	{Name: "troubleshoot_site", Title: "Troubleshoot a site",
		Description: "Find out why a site isn't working, and how to fix it.",
		Arguments: []promptArg{
			{Name: "site", Description: "The site's domain", Required: true},
			{Name: "problem", Description: "What's wrong, in your words (such as \"it shows error 500\")"},
		}},
	{Name: "server_checkup", Title: "Server check-up",
		Description: "Go over the server's health, security and backups, and list what needs attention."},
}

func promptText(name string, args map[string]string) (string, error) {
	switch name {
	case "troubleshoot_site":
		site := strings.TrimSpace(args["site"])
		if site == "" {
			return "", errors.New("troubleshoot_site needs the site's domain")
		}
		problem := strings.TrimSpace(args["problem"])
		if problem == "" {
			problem = "something is wrong with it"
		}
		return fmt.Sprintf(`My site %s, on my Project OWN (Open Web Node) server, has a problem: %s.

Find out why. Start with get_site and site_logs (the error and php logs first, then access, or app for a Node.js or Python site). If the cause could be the server rather than the site, use run_doctor. Look at deploy_status if it started after a deploy.

Then explain the cause in plain words, and suggest the fix. Don't change anything until I say so.`, site, problem), nil
	case "server_checkup":
		return `Give my Project OWN (Open Web Node) server a check-up.

Use run_doctor, security_status, list_sites (certificates), and list_backups for the sites that matter most. Then list what needs attention, most important first, each with why it matters and how to fix it. Keep it short, and don't change anything.`, nil
	}
	return "", fmt.Errorf("there's no prompt called %q", name)
}
