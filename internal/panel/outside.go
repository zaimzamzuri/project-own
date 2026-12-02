package panel

// "Can the internet reach me?": the panel asks check-host.net, a free
// outside service, to connect to this server's open TCP ports from a few
// places. The firewall here can say a port is open while the cloud
// provider's own firewall (Oracle's security lists, AWS's security groups)
// or a home router still blocks it; only a look from outside tells. It runs
// only when an admin asks, since it gives that service the server's address
// and ports.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// checkHost is where port checks go (a variable, for tests).
var checkHost = "https://check-host.net"

// PortFromOutside is how one port looked from outside.
type PortFromOutside struct {
	Port    string   `json:"port"`             // 443/tcp
	What    string   `json:"what"`             // what it's open for
	Reached int      `json:"reached"`          // places that connected
	Tried   int      `json:"tried"`            // places that answered at all
	Limited bool     `json:"limited"`          // the panel, kept to chosen addresses on purpose
	Errors  []string `json:"errors,omitempty"` // what the others saw
}

func (s *Server) outsideCheck(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	resp, err := s.call(ctx, nil, "net.publicip", nil)
	if err != nil {
		return nil, err
	}
	var ip string
	json.Unmarshal(resp.Result, &ip)
	rules := s.firewallRules(ctx, false)
	var ssh []int
	if st, err := s.call(ctx, nil, "firewall.status", nil); err == nil {
		var x struct {
			SSH []int `json:"sshPorts"`
		}
		json.Unmarshal(st.Result, &x)
		ssh = x.SSH
	}
	ports := map[string]string{}
	for _, pt := range rules.Ports {
		if strings.HasSuffix(pt, "/tcp") {
			ports[pt] = portPurpose(pt)
		}
	}
	for _, n := range ssh {
		ports[strconv.Itoa(n)+"/tcp"] = "SSH"
	}
	panel := strconv.Itoa(rules.PanelPort) + "/tcp"
	ports[panel] = "this panel"
	var list []string
	for pt := range ports {
		list = append(list, pt)
	}
	sort.Slice(list, func(i, j int) bool { return portNum(list[i]) < portNum(list[j]) })
	if len(list) > 12 {
		list = list[:12] // a few game ports are enough to tell
	}
	out := make([]PortFromOutside, len(list))
	var wg sync.WaitGroup
	for i, pt := range list {
		out[i] = PortFromOutside{Port: pt, What: ports[pt]}
		if pt == panel && len(rules.PanelFrom) > 0 {
			out[i].Limited = true // closed to the internet on purpose
			continue
		}
		wg.Add(1)
		go func(i int, port int) {
			defer wg.Done()
			out[i].Reached, out[i].Tried, out[i].Errors = tcpFromOutside(ctx, ip, port)
		}(i, portNum(pt))
	}
	wg.Wait()
	s.audited(r, p, "firewall.outside", ip, nil)
	return map[string]any{"ip": ip, "ports": out, "by": "check-host.net"}, nil
}

func portNum(pt string) int {
	n, _ := strconv.Atoi(strings.SplitN(pt, "/", 2)[0])
	return n
}

func portPurpose(pt string) string {
	switch pt {
	case "80/tcp":
		return "web (http)"
	case "443/tcp":
		return "web (https)"
	case "25/tcp":
		return "email from other servers"
	case "465/tcp", "587/tcp":
		return "sending email"
	case "993/tcp":
		return "reading email"
	}
	return "opened for an app or game"
}

// tcpFromOutside asks check-host.net to connect from three places, and
// says how many could (of how many answered), with what the others saw.
func tcpFromOutside(ctx context.Context, ip string, port int) (reached, tried int, errs []string) {
	get := func(path string, v any) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, checkHost+path, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "application/json")
		resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("check-host.net answered %d", resp.StatusCode)
		}
		return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(v)
	}
	var start struct {
		ID    string                     `json:"request_id"`
		Nodes map[string]json.RawMessage `json:"nodes"`
	}
	host := url.QueryEscape(fmt.Sprintf("%s:%d", ip, port))
	if err := get("/check-tcp?host="+host+"&max_nodes=3", &start); err != nil || start.ID == "" {
		if err == nil {
			err = errors.New("no check was started")
		}
		return 0, 0, []string{"couldn't ask check-host.net: " + err.Error()}
	}
	for wait := 0; wait < 12; wait++ {
		select {
		case <-ctx.Done():
			return reached, tried, append(errs, "it took too long")
		case <-time.After(2 * time.Second):
		}
		var res map[string]json.RawMessage
		if get("/check-result/"+url.PathEscape(start.ID), &res) != nil {
			continue
		}
		reached, tried, errs = 0, 0, nil
		pending := 0
		for _, raw := range res {
			var r []struct {
				Time  *float64 `json:"time"`
				Error string   `json:"error"`
			}
			if string(raw) == "null" || json.Unmarshal(raw, &r) != nil || len(r) == 0 {
				pending++
				continue
			}
			tried++
			if r[0].Time != nil && r[0].Error == "" {
				reached++
			} else if r[0].Error != "" {
				errs = append(errs, r[0].Error)
			}
		}
		if pending == 0 && len(res) > 0 {
			break
		}
	}
	return reached, tried, errs
}
