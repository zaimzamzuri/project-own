package helper

// Ports Docker publishes. Docker forwards a published port to its
// container itself, before the server's firewall looks (the firewall holds
// what comes in for the server, and a published port's traffic is passed
// on instead), so a container run with -p 8080:80 can be reached from the
// internet whatever the firewall says. Project OWN's own apps publish on
// 127.0.0.1 only; Doctor warns about the others.

import (
	"context"
	"encoding/json"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/sysx"
)

// Published is one port a running container publishes.
type Published struct {
	Container string `json:"container"`
	Project   string `json:"project,omitempty"` // its Compose project (own-ID for an app of Project OWN's)
	HostIP    string `json:"hostIp"`            // "0.0.0.0", "::", "127.0.0.1"...
	Port      int    `json:"port"`              // on the server
	Proto     string `json:"proto"`             // tcp or udp
	Inside    string `json:"inside"`            // the container's port, such as 80/tcp
}

// dockerInspect is the part of docker inspect read here.
type dockerInspect struct {
	Name   string `json:"Name"`
	Config struct {
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	NetworkSettings struct {
		Ports map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"Ports"`
	} `json:"NetworkSettings"`
}

// publishedPorts reads what docker inspect says of the running containers.
func publishedPorts(raw []byte) []Published {
	var list []dockerInspect
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var out []Published
	for _, c := range list {
		for inside, binds := range c.NetworkSettings.Ports {
			_, proto, _ := strings.Cut(inside, "/")
			if proto == "" {
				proto = "tcp"
			}
			for _, b := range binds {
				port, err := strconv.Atoi(b.HostPort)
				if err != nil || port <= 0 {
					continue
				}
				ip := b.HostIP
				if ip == "" {
					ip = "0.0.0.0"
				}
				out = append(out, Published{Container: strings.TrimPrefix(c.Name, "/"), Project: c.Config.Labels["com.docker.compose.project"],
					HostIP: ip, Port: port, Proto: proto, Inside: inside})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Container != out[j].Container {
			return out[i].Container < out[j].Container
		}
		return out[i].Port < out[j].Port
	})
	return out
}

func init() {
	register("docker.published", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		out := []Published{}
		if _, err := exec.LookPath("docker"); err != nil {
			return out, nil
		}
		r, err := sysx.Run(ctx, 30*time.Second, nil, "docker", "ps", "--quiet")
		ids := strings.Fields(r.Output)
		if err != nil || len(ids) == 0 {
			return out, nil // Docker not running, or nothing running
		}
		args := append([]string{"inspect", "--type", "container"}, ids...)
		ri, err := sysx.Run(ctx, time.Minute, nil, "docker", args...)
		if err != nil {
			return out, nil
		}
		if p := publishedPorts([]byte(ri.Output)); p != nil {
			out = p
		}
		return out, nil
	})
}
