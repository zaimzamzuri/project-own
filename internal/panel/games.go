package panel

// Game servers from the catalogue, such as Minecraft. Unlike other apps they
// have no site: players connect straight to a public port, which the
// firewall opens while the server exists.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/apps"
	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/store"
	"github.com/projectownhq/own/riftline"
)

// defaultHeap is the memory a Java game server gets unless the owner picks:
// half the server, less what the rest needs, within sensible bounds.
func defaultHeap(totalMB, min int) int {
	h := totalMB/2 - 512
	if h < min {
		h = min
	}
	if h > 8192 {
		h = 8192
	}
	return h / 256 * 256
}

// portFree says whether nothing on the server listens on port.
func portFree(port int, protocol string) bool {
	addr := ":" + strconv.Itoa(port)
	if protocol == "udp" {
		c, err := net.ListenPacket("udp", addr)
		if err != nil {
			return false
		}
		c.Close()
		return true
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	l.Close()
	return true
}

// reserveGamePort picks the game's usual port, or the next free one, and
// holds it until release is called.
func (s *Server) reserveGamePort(g *apps.Game) (int, func(), error) {
	s.appMu.Lock()
	defer s.appMu.Unlock()
	taken := map[int]bool{}
	s.store.View(func(st *store.State) {
		for _, a := range st.Apps {
			taken[a.Port] = true
		}
	})
	for p := range s.appsBusy {
		taken[p] = true
	}
	for p := g.Port; p < g.Port+100; p++ {
		if taken[p] || !portFree(p, g.Protocol) {
			continue
		}
		if s.appsBusy == nil {
			s.appsBusy = map[int]string{}
		}
		s.appsBusy[p] = "game"
		return p, func() {
			s.appMu.Lock()
			delete(s.appsBusy, p)
			s.appMu.Unlock()
		}, nil
	}
	return 0, nil, errf(http.StatusConflict, fmt.Sprintf("ports %d to %d are all in use", g.Port, g.Port+99))
}

func (s *Server) installGame(r *http.Request, p *principal, app *apps.App, eula bool, memoryMB int, options map[string]string, anyway bool) (any, error) {
	g := app.Game
	if g.EULA != "" && !eula {
		return nil, errf(http.StatusBadRequest, "accept "+app.Title+"'s licence (EULA) first")
	}
	opts, err := g.CheckOptions(options)
	if err != nil {
		return nil, errf(http.StatusBadRequest, err.Error())
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	si := s.sysInfo(ctx)
	cancel()
	var why string
	s.store.View(func(st *store.State) { why = s.blocked(app, si, st) })
	if why != "" {
		return nil, errf(http.StatusConflict, app.Title+": "+why)
	}
	memory, disk := tooSmall(app, si)
	if disk != "" {
		return nil, errf(http.StatusConflict, app.Title+" "+disk)
	}
	if memory != "" && !anyway {
		return nil, errf(http.StatusConflict, app.Title+" "+memory)
	}
	if g.MinHeapMB > 0 {
		if memoryMB == 0 {
			memoryMB = defaultHeap(si.MemTotalMB, g.MinHeapMB)
		}
		if memoryMB < g.MinHeapMB || (si.MemTotalMB > 0 && memoryMB > si.MemTotalMB-256) {
			return nil, errf(http.StatusBadRequest, fmt.Sprintf("give it between %d MB and %d MB of memory", g.MinHeapMB, si.MemTotalMB-256))
		}
	} else {
		memoryMB = 0
	}
	if g.Discover {
		// Its ports are its own, so there's one of each game per server.
		var dup bool
		s.store.View(func(st *store.State) {
			for _, a := range st.Apps {
				if a.Name == app.Name && a.Options["game"] == opts["game"] {
					dup = true
				}
			}
		})
		if dup {
			name, _, _ := apps.LGSMGame(opts["game"])
			return nil, errf(http.StatusConflict, name+" is already installed: a server can run one of each game, since each uses its own ports")
		}
	}
	port, release, err := 0, func() {}, error(nil)
	if !g.Discover {
		if port, release, err = s.reserveGamePort(g); err != nil {
			return nil, err
		}
	}
	secrets := map[string]string{}
	for _, n := range app.SecretNames() {
		secrets[n] = auth.RandomString(24)
	}
	appID := auth.RandomID()
	public := strconv.Itoa(port) + "/" + g.Protocol
	if g.Discover {
		public = ""
	}
	host := requestHost(r)
	j := s.startJob("Install "+app.Title, p.user.ID, func(ctx context.Context, j *Job) (any, error) {
		defer release()
		s.freshAppList(ctx, j)
		rec := &store.App{ID: appID, Name: app.Name, Version: app.Version, Port: port, Public: public, MemoryMB: memoryMB, Options: opts, CreatedAt: time.Now().UTC()}
		s.store.Update(func(st *store.State) error {
			st.Apps = append(st.Apps, rec)
			st.Plans = append(st.Plans, defaultAppPlan(app, appID))
			return nil
		})
		resp, err := s.call(ctx, j, "app.install", map[string]any{"id": appID, "name": app.Name, "port": port,
			"secrets": secrets, "memoryMb": memoryMB, "options": opts})
		if err != nil {
			j.logf("Removing what was set up, so nothing is left half-installed")
			s.removeAppNow(ctx, j, appID, true)
			s.audited(r, p, "app.install", app.Name+" on port "+public, err)
			return nil, err
		}
		s.appIs(appID, resp)
		var ports []string
		if g.Discover {
			if ports, err = s.discoverPorts(ctx, j, rec); err != nil {
				j.logf("Removing what was set up, so nothing is left half-installed")
				s.removeAppNow(ctx, j, appID, true)
				s.audited(r, p, "app.install", app.Name+" "+opts["game"], err)
				return nil, err
			}
			public = ports[0]
		} else {
			ports = []string{public}
		}
		j.logf("Opening %s in the firewall", strings.Join(ports, ", "))
		s.refreshFirewall(ctx, j)
		s.audited(r, p, "app.install", app.Name+" on "+strings.Join(ports, ", "), nil)
		res := map[string]any{"appId": appID, "port": port, "public": public, "ports": ports, "after": app.After, "login": []any{}}
		if g.RelayKey != "" {
			res["relayCode"], res["relayError"] = relayCode(host, port, secrets[g.RelayKey])
		}
		return res, nil
	})
	return map[string]string{"job": j.ID, "appId": appID}, nil
}

// gameCommand sends a command to a game server's console. Commands such as
// op change who runs the server, so each one goes in the activity log.
func (s *Server) gameCommand(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	rec, err := s.appFor(r)
	if err != nil {
		return nil, err
	}
	var a struct {
		Command string `json:"command"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "app.command", map[string]any{"id": rec.ID, "name": rec.Name, "options": rec.Options, "command": a.Command})
	s.audited(r, p, "app.command", rec.Name+": "+a.Command, err)
	if err != nil {
		return nil, err
	}
	var out map[string]string
	json.Unmarshal(resp.Result, &out)
	return out, nil
}

// discoverPorts asks a game that uses the server's own network which
// ports it listens on, and keeps them for the firewall.
func (s *Server) discoverPorts(ctx context.Context, j *Job, rec *store.App) ([]string, error) {
	resp, err := s.call(ctx, j, "app.ports", map[string]any{"id": rec.ID, "name": rec.Name, "options": rec.Options})
	if err != nil {
		return nil, err
	}
	var out struct {
		Ports []string `json:"ports"`
	}
	json.Unmarshal(resp.Result, &out)
	var ports []string
	for _, p := range out.Ports {
		if gamePortRe.MatchString(p) {
			ports = append(ports, p)
		}
	}
	if len(ports) == 0 {
		return nil, fmt.Errorf("the game didn't say which ports it uses")
	}
	s.store.Update(func(st *store.State) error {
		for _, a := range st.Apps {
			if a.ID == rec.ID {
				a.Public, a.MorePorts = ports[0], ports[1:]
			}
		}
		return nil
	})
	if j != nil {
		j.logf("It uses %s", strings.Join(ports, ", "))
	}
	return ports, nil
}

var gamePortRe = regexp.MustCompile(`^([1-9][0-9]{1,4})/(tcp|udp)$`)

// gamePorts are the public ports of installed game servers, for the
// firewall.
func gamePorts(st *store.State) []string {
	var out []string
	for _, a := range st.Apps {
		if a.Public != "" {
			out = append(out, a.Public)
			out = append(out, a.MorePorts...)
		}
	}
	return out
}

// requestHost is the server's name or address as the browser reached it,
// which is also where players' apps can reach it.
func requestHost(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.Host); err == nil {
		return h
	}
	return r.Host
}

// relayCode is a Riftline relay's code, or why there's none.
func relayCode(host string, port int, key string) (code, problem string) {
	code, err := riftline.Code(host, port, key)
	if err != nil {
		return "", err.Error()
	}
	return code, ""
}

// gameRelayCode shows a Riftline relay's code again: its key is read
// back from the server, where the app keeps it.
func (s *Server) gameRelayCode(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	rec, err := s.appFor(r)
	if err != nil {
		return nil, err
	}
	app, err := apps.Get(rec.Name)
	if err != nil || app.Game == nil || app.Game.RelayKey == "" {
		return nil, errf(http.StatusBadRequest, "this app isn't a Riftline relay")
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	resp, err := s.call(ctx, nil, "app.secret", map[string]string{"id": rec.ID, "name": rec.Name, "secret": app.Game.RelayKey})
	if err != nil {
		return nil, err
	}
	var out struct {
		Value string `json:"value"`
	}
	json.Unmarshal(resp.Result, &out)
	code, problem := relayCode(requestHost(r), rec.Port, out.Value)
	if problem != "" {
		return nil, errf(http.StatusBadRequest, problem)
	}
	return map[string]string{"code": code}, nil
}
