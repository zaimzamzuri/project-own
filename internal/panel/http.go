package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"

	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/internal/web"
)

type ctxKey int

const (
	keyPrincipal ctxKey = iota
	keyCLI
	keyMCP // a request an AI assistant made through the MCP server
)

// apiError is an error with an HTTP status and a plain-language message.
type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

func errf(status int, msg string) error { return &apiError{status, msg} }

var (
	errNotAllowed = errf(http.StatusForbidden, "you don't have access to that")
	errNotFound   = errf(http.StatusNotFound, "not found")
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	var ae *apiError
	if errors.As(err, &ae) {
		writeJSON(w, ae.status, map[string]string{"error": ae.msg})
		return
	}
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
}

// decodeBody reads a small JSON body and refuses unknown fields.
func decodeBody(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		return errf(http.StatusBadRequest, "the request couldn't be read: "+err.Error())
	}
	return nil
}

// finishBody reads what is left of a request's body before the answer goes
// out. Over HTTP/2, answering while the body is still arriving makes the
// server reset the stream once the answer is sent (RFC 9113, 8.1), and some
// clients, curl 7.88 on Debian 12 among them, then drop the answer. Handlers
// that start a job and ignore the body ("{}") hit this now and then.
func finishBody(r *http.Request) {
	if r.Body != nil && r.Method != http.MethodGet && r.Method != http.MethodHead {
		io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20))
	}
}

// h adapts a handler that returns (result, error) and needs a signed-in principal.
func (s *Server) h(fn func(r *http.Request, p *principal) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := s.authenticate(w, r)
		if err != nil {
			finishBody(r)
			writeErr(w, err)
			return
		}
		res, err := fn(r, p)
		finishBody(r)
		if err != nil {
			// A refused change goes in the activity log: it can be the first
			// sign of a leaked token. Refused reads are left out, since the
			// UI asks for some pages that not everyone may see.
			var ae *apiError
			if r.Method != http.MethodGet && errors.As(err, &ae) && ae.status == http.StatusForbidden {
				s.audited(r, p, "denied", r.Method+" "+r.URL.Path, err)
			}
			writeErr(w, err)
			return
		}
		if res == nil {
			res = map[string]bool{"ok": true}
		}
		writeJSON(w, http.StatusOK, res)
	}
}

// open adapts a handler that needs no sign-in (login, setup).
func open(fn func(w http.ResponseWriter, r *http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := fn(w, r)
		finishBody(r)
		if err != nil {
			writeErr(w, err)
			return
		}
		if res == nil {
			res = map[string]bool{"ok": true}
		}
		writeJSON(w, http.StatusOK, res)
	}
}

func (s *Server) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// onlyFrom keeps the panel to the addresses chosen on the Firewall page
// even when the firewall doesn't (it's off, or another firewall is in
// charge): anyone else gets a plain refusal, before any page or sign-in.
// The root-only CLI socket always answers.
func (s *Server) onlyFrom(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cli, _ := r.Context().Value(keyCLI).(bool); !cli && r.RemoteAddr != "" && r.RemoteAddr != "@" {
			var from []string
			s.store.View(func(st *store.State) { from = st.Settings.PanelFrom })
			if !panelReachable(clientIP(r), from) {
				http.Error(w, "This panel only answers the addresses its owner chose.", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func clientIP(r *http.Request) string {
	if r.RemoteAddr == "" || r.RemoteAddr == "@" { // the root-only CLI socket
		return "this server"
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// cliConnContext marks requests on the CLI socket from root.
func cliConnContext(ctx context.Context, c net.Conn) context.Context {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return ctx
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return ctx
	}
	var uid uint32 = 1<<32 - 1
	raw.Control(func(fd uintptr) {
		if cred, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED); err == nil {
			uid = cred.Uid
		}
	})
	if uid == 0 {
		return context.WithValue(ctx, keyCLI, true)
	}
	return ctx
}

func (s *Server) routes() {
	m := http.NewServeMux()
	m.Handle("GET /", web.Handler())

	m.HandleFunc("GET /api/health", open(func(w http.ResponseWriter, r *http.Request) (any, error) {
		return map[string]string{"status": "ok", "version": s.cfg.Version}, nil
	}))
	// setup and sign-in
	m.HandleFunc("GET /api/setup/status", open(s.setupStatus))
	m.HandleFunc("POST /api/setup/begin", open(s.setupBegin))
	m.HandleFunc("POST /api/setup/owner", open(s.setupOwner))
	m.HandleFunc("POST /api/setup/totp", open(s.setupTOTP))
	m.HandleFunc("POST /api/login", open(s.login))
	m.HandleFunc("POST /api/login/link", open(s.linkLogin))
	m.HandleFunc("POST /api/desktop/link", s.h(s.desktopLink))
	m.HandleFunc("POST /api/cli/reset-link", s.h(s.resetLinkFor))
	m.HandleFunc("POST /api/reset/check", open(s.resetCheck))
	m.HandleFunc("POST /api/reset", open(s.resetUse))
	m.HandleFunc("POST /api/logout", open(s.logout))
	m.HandleFunc("GET /api/me", s.h(s.me))
	m.HandleFunc("POST /api/me/password", s.h(s.changePassword))
	m.HandleFunc("POST /api/me/totp/begin", s.h(s.totpBegin))
	m.HandleFunc("POST /api/me/totp/verify", s.h(s.totpVerify))
	m.HandleFunc("GET /api/presets", s.h(s.listPresets))
	m.HandleFunc("POST /api/setup/preset", s.h(s.setupPreset))
	m.HandleFunc("POST /api/setup/finish", s.h(s.setupFinish))

	// sites, databases, backups
	m.HandleFunc("GET /api/sites", s.h(s.listSites))
	m.HandleFunc("POST /api/sites", s.h(s.createSite))
	m.HandleFunc("GET /api/sites/{id}", s.h(s.getSite))
	m.HandleFunc("PATCH /api/sites/{id}", s.h(s.updateSite))
	m.HandleFunc("DELETE /api/sites/{id}", s.h(s.deleteSite))
	m.HandleFunc("POST /api/sites/{id}/ssl", s.h(s.issueSSL))
	m.HandleFunc("GET /api/bin", s.h(s.listBin))
	m.HandleFunc("POST /api/bin/{id}/restore", s.h(s.restoreFromBin))
	m.HandleFunc("DELETE /api/bin/{id}", s.h(s.purgeFromBin))
	m.HandleFunc("GET /api/databases", s.h(s.listDatabases))
	m.HandleFunc("POST /api/databases", s.h(s.createDatabase))
	m.HandleFunc("DELETE /api/databases/{name}", s.h(s.dropDatabase))
	m.HandleFunc("GET /api/databases/{name}/export", s.exportDatabase)
	m.HandleFunc("POST /api/databases/{name}/import", s.importDatabase)
	m.HandleFunc("POST /api/databases/{name}/password", s.h(s.resetDatabasePassword))
	m.HandleFunc("GET /api/sites/{id}/backups", s.h(s.listBackups))
	m.HandleFunc("POST /api/sites/{id}/backups", s.h(s.runBackup))
	m.HandleFunc("POST /api/sites/{id}/restore", s.h(s.restoreBackup))
	m.HandleFunc("POST /api/sites/{id}/staging", s.h(s.makeStaging))
	m.HandleFunc("GET /api/sites/{id}/tasks", s.h(s.listTasks))
	m.HandleFunc("POST /api/sites/{id}/tasks", s.h(s.addTask))
	m.HandleFunc("PUT /api/sites/{id}/tasks/{task}", s.h(s.updateTask))
	m.HandleFunc("DELETE /api/sites/{id}/tasks/{task}", s.h(s.deleteTask))
	m.HandleFunc("POST /api/sites/{id}/tasks/{task}/run", s.h(s.runTask))
	m.HandleFunc("GET /api/alerts", s.h(s.getAlerts))
	m.HandleFunc("PUT /api/alerts", s.h(s.setAlertSettings))
	m.HandleFunc("POST /api/alerts/channels", s.h(s.addAlertChannel))
	m.HandleFunc("DELETE /api/alerts/channels/{id}", s.h(s.removeAlertChannel))
	m.HandleFunc("POST /api/alerts/test", s.h(s.testAlerts))
	m.HandleFunc("POST /api/alerts/check", s.h(s.checkAlertsNow))
	m.HandleFunc("POST /api/sites/{id}/staging/push", s.h(s.pushStaging))
	m.HandleFunc("PUT /api/sites/{id}/backup-plan", s.h(s.setBackupPlan))
	m.HandleFunc("GET /api/sites/{id}/deploy", s.h(s.getDeploy))
	m.HandleFunc("PUT /api/sites/{id}/deploy", s.h(s.setDeploy))
	m.HandleFunc("DELETE /api/sites/{id}/deploy", s.h(s.removeDeploy))
	m.HandleFunc("POST /api/sites/{id}/deploy", s.h(s.runDeploy))
	m.HandleFunc("POST /api/sites/{id}/deploy/rollback", s.h(s.rollbackDeploy))
	m.HandleFunc("GET /api/sites/{id}/deploy/files", s.h(s.getSharedFile))
	m.HandleFunc("PUT /api/sites/{id}/deploy/files", s.h(s.setSharedFile))
	m.HandleFunc("POST /api/hooks/deploy/{id}", open(s.deployHook))
	m.HandleFunc("GET /api/sites/{id}/sftp", s.h(s.getSFTP))
	m.HandleFunc("POST /api/sites/{id}/sftp", s.h(s.setSFTP))
	m.HandleFunc("DELETE /api/sites/{id}/sftp", s.h(s.disableSFTP))
	m.HandleFunc("GET /api/sites/{id}/share", s.h(s.getShare))
	m.HandleFunc("POST /api/sites/{id}/share", s.h(s.startShare))
	m.HandleFunc("DELETE /api/sites/{id}/share", s.h(s.stopShare))

	// people and access
	m.HandleFunc("GET /api/users", s.h(s.listUsers))
	m.HandleFunc("POST /api/users", s.h(s.createUser))
	m.HandleFunc("PATCH /api/users/{id}", s.h(s.updateUser))
	m.HandleFunc("DELETE /api/users/{id}", s.h(s.deleteUser))
	m.HandleFunc("GET /api/tokens", s.h(s.listTokens))
	m.HandleFunc("POST /api/tokens", s.h(s.createToken))
	m.HandleFunc("DELETE /api/tokens/{id}", s.h(s.deleteToken))

	// server
	m.HandleFunc("GET /api/system", s.h(s.systemInfo))
	m.HandleFunc("GET /api/packages", s.h(s.listPackages))
	m.HandleFunc("POST /api/webserver", s.h(s.switchWebServer))
	m.HandleFunc("POST /api/packages/install", s.h(s.installPackages))
	m.HandleFunc("POST /api/packages/remove", s.h(s.removePackage))
	m.HandleFunc("GET /api/firewall", s.h(s.getFirewall))
	m.HandleFunc("PUT /api/firewall", s.h(s.setFirewall))
	m.HandleFunc("POST /api/firewall/confirm", s.h(s.confirmFirewall))
	m.HandleFunc("POST /api/firewall/outside", s.h(s.outsideCheck))
	m.HandleFunc("GET /api/syslog", s.h(s.getSyslog))
	m.HandleFunc("PUT /api/syslog", s.h(s.setSyslog))
	m.HandleFunc("DELETE /api/syslog", s.h(s.removeSyslog))
	m.HandleFunc("POST /api/syslog/test", s.h(s.testSyslog))
	m.HandleFunc("GET /api/apps", s.h(s.listApps))
	m.HandleFunc("POST /api/apps", s.h(s.installApp))
	m.HandleFunc("DELETE /api/apps/{id}", s.h(s.removeApp))
	m.HandleFunc("POST /api/apps/{id}/update", s.h(s.updateApp))
	m.HandleFunc("POST /api/apps/{id}/command", s.h(s.gameCommand))
	m.HandleFunc("GET /api/apps/{id}/relay-code", s.h(s.gameRelayCode))
	m.HandleFunc("GET /api/apps/community", s.h(s.communityApps))
	m.HandleFunc("GET /api/runtimes", s.h(s.listRuntimes))
	m.HandleFunc("GET /api/runtimes/here", s.h(s.listRuntimesHere))
	m.HandleFunc("POST /api/runtimes/update", s.h(s.updateRuntime))
	m.HandleFunc("GET /api/phpapps", s.h(s.listPHPApps))
	m.HandleFunc("GET /api/sites/{id}/phpapp", s.h(s.getPHPApp))
	m.HandleFunc("POST /api/sites/{id}/phpapp", s.h(s.installPHPApp))
	m.HandleFunc("POST /api/sites/{id}/phpapp/update", s.h(s.updatePHPApp))
	m.HandleFunc("GET /api/sites/{id}/optimize", s.h(s.getOptimize))
	m.HandleFunc("POST /api/sites/{id}/preview", s.h(s.setPreview))
	m.HandleFunc("GET /api/settings/preview", s.h(s.getPreviewDomain))
	m.HandleFunc("PUT /api/settings/preview", s.h(s.setPreviewDomain))
	m.HandleFunc("GET /api/sites/{id}/limits", s.h(s.getLimits))
	m.HandleFunc("PUT /api/sites/{id}/limits", s.h(s.setLimits))
	m.HandleFunc("GET /api/usage", s.h(s.usageList))
	m.HandleFunc("POST /api/balancers/probe", s.h(s.probeBackends))
	m.HandleFunc("GET /api/sites/{id}/balancer", s.h(s.getBalancer))
	m.HandleFunc("PUT /api/sites/{id}/balancer", s.h(s.setBalancer))
	m.HandleFunc("POST /api/sites/{id}/balancer/check", s.h(s.proveBalancer))
	m.HandleFunc("POST /api/sites/{id}/optimize", s.h(s.setOptimize))
	m.HandleFunc("GET /api/apps/{id}/backups", s.h(s.listAppBackups))
	m.HandleFunc("POST /api/apps/{id}/backups", s.h(s.runAppBackup))
	m.HandleFunc("POST /api/apps/{id}/restore", s.h(s.restoreAppBackup))
	m.HandleFunc("PUT /api/apps/{id}/backup-plan", s.h(s.setAppBackupPlan))
	m.HandleFunc("GET /api/apps/{id}/logs", s.h(s.appLogs))
	m.HandleFunc("GET /api/security", s.h(s.getSecurity))
	m.HandleFunc("POST /api/security/unban", s.h(s.unban))
	m.HandleFunc("POST /api/security/audit", s.h(s.runAudit))
	m.HandleFunc("POST /api/security/scan", s.h(s.runMalwareScan))
	m.HandleFunc("PUT /api/security/settings", s.h(s.setSecuritySettings))
	m.HandleFunc("GET /api/sites/{id}/app", s.h(s.getSiteApp))
	m.HandleFunc("PUT /api/sites/{id}/app", s.h(s.setSiteApp))
	m.HandleFunc("POST /api/sites/{id}/app/{do}", s.h(s.controlSiteApp))
	m.HandleFunc("GET /api/sites/{id}/app/logs", s.h(s.siteAppLogs))
	m.HandleFunc("GET /api/sites/{id}/app/env", s.h(s.getSiteAppEnv))
	m.HandleFunc("PUT /api/sites/{id}/app/env", s.h(s.setSiteAppEnv))
	m.HandleFunc("GET /api/sites/{id}/logs", s.h(s.siteLogs))
	m.HandleFunc("GET /api/mail", s.h(s.getMail))
	m.HandleFunc("PUT /api/mail/settings", s.h(s.setMailSettings))
	m.HandleFunc("GET /api/mail/log", s.h(s.mailLog))
	m.HandleFunc("POST /api/mail/domains", s.h(s.enableMail))
	m.HandleFunc("DELETE /api/mail/domains/{domain}", s.h(s.disableMail))
	m.HandleFunc("GET /api/mail/domains/{domain}/dns", s.h(s.checkMailDNS))
	m.HandleFunc("POST /api/mail/mailboxes", s.h(s.addMailbox))
	m.HandleFunc("PATCH /api/mail/mailboxes/{address}", s.h(s.changeMailbox))
	m.HandleFunc("DELETE /api/mail/mailboxes/{address}", s.h(s.deleteMailbox))
	m.HandleFunc("POST /api/mail/aliases", s.h(s.addMailAlias))
	m.HandleFunc("DELETE /api/mail/aliases/{address}", s.h(s.deleteMailAlias))
	m.HandleFunc("POST /api/mcp", s.mcp)
	m.HandleFunc("GET /api/mcp", s.mcp)
	m.HandleFunc("DELETE /api/mcp", s.mcp)
	m.HandleFunc("POST /api/import/cpanel", s.uploadCPanel)
	m.HandleFunc("POST /api/import/cpanel/{id}/inspect", s.h(s.inspectCPanel))
	m.HandleFunc("POST /api/import/cpanel/{id}/run", s.h(s.runCPanelImport))
	m.HandleFunc("DELETE /api/import/cpanel/{id}", s.h(s.cancelCPanel))
	m.HandleFunc("GET /api/backups/offsite", s.h(s.getOffsite))
	m.HandleFunc("PUT /api/backups/offsite", s.h(s.setOffsite))
	m.HandleFunc("DELETE /api/backups/offsite", s.h(s.removeOffsite))
	m.HandleFunc("GET /api/backups/offsite/key", s.h(s.offsiteKey))
	m.HandleFunc("GET /api/backups/offsite/sites", s.h(s.offsiteList))
	m.HandleFunc("POST /api/backups/offsite/copy", s.h(s.copyOffsiteNow))
	m.HandleFunc("GET /api/backups/kit", s.h(s.getKit))
	m.HandleFunc("POST /api/backups/recover", s.h(s.recoverSites))
	m.HandleFunc("GET /api/mirror", s.h(s.mirrorList))
	m.HandleFunc("GET /api/mirror/{id}/files", s.h(s.mirrorFiles))
	m.HandleFunc("GET /api/mirror/{id}/file", s.mirrorFile)
	m.HandleFunc("GET /api/remote", s.h(s.getRemote))
	m.HandleFunc("POST /api/remote/tailscale", s.h(s.tailscaleConnect))
	m.HandleFunc("POST /api/remote/tailscale/logout", s.h(s.tailscaleLogout))
	m.HandleFunc("PUT /api/remote/panel-access", s.h(s.setPanelAccess))
	m.HandleFunc("PUT /api/remote/tunnel", s.h(s.setTunnel))
	m.HandleFunc("DELETE /api/remote/tunnel", s.h(s.removeTunnel))
	m.HandleFunc("GET /api/doctor", s.h(s.doctor))
	m.HandleFunc("POST /api/doctor/mail", s.h(s.checkMail))
	m.HandleFunc("GET /api/audit", s.h(s.listAudit))
	m.HandleFunc("GET /api/jobs/{id}", s.h(s.getJob))
	m.HandleFunc("GET /api/update", s.h(s.getUpdate))
	m.HandleFunc("POST /api/update/check", s.h(s.postUpdateCheck))
	m.HandleFunc("PUT /api/update/settings", s.h(s.setUpdateSettings))
	m.HandleFunc("POST /api/update", s.h(s.postUpdate))
	m.HandleFunc("DELETE /api/update/undone", s.h(s.dismissUndone))
	s.mux = m
}

// audited records an action in the audit log.
func (s *Server) audited(r *http.Request, p *principal, action, target string, err error) {
	e := store.Entry{Action: action, Target: target, OK: err == nil}
	if r != nil {
		e.IP = clientIP(r)
	}
	if p != nil {
		e.Actor, e.Via = p.user.Username, p.via
		if p.mcp {
			e.Via += " via MCP"
		}
	} else {
		e.Actor, e.Via = "anonymous", "panel"
	}
	if err != nil {
		e.Detail = err.Error()
		if len(e.Detail) > 300 {
			e.Detail = e.Detail[:300]
		}
	}
	s.audit.Add(e)
}

func trimLower(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// plural writes a count with its noun: "1 site", "3 sites".
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
