package panel

// The community app catalogue: Docker app templates that anyone can add to
// by pull request, at github.com/zaimzamzuri/own-community-apps. Project OWN
// hasn't checked them the way it checks its own catalogue, so they install
// as your own apps: Docker Compose expands each one on the server, and the
// helper holds it to what an app may do (apps.CheckCompose) before it runs.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/apps"
)

const communityIndex = "https://zaimzamzuri.github.io/own-community-apps/index.json"

// communityApp is one template in the community catalogue.
type communityApp struct {
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Category    string         `json:"category"`
	Homepage    string         `json:"homepage"`
	Service     string         `json:"service"`
	Port        int            `json:"port"`
	MemoryMB    int            `json:"memoryMb"`
	DiskMB      int            `json:"diskMb"`
	After       string         `json:"after,omitempty"`
	Compose     string         `json:"compose"`
	Folders     map[string]int `json:"folders,omitempty"`
}

type communityCache struct {
	mu   sync.Mutex
	at   time.Time
	apps []communityApp
}

var (
	communityNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
	homepageRe      = regexp.MustCompile(`^https://[^\s"'<>]{1,200}$`)
)

func (s *Server) communityApps(r *http.Request, p *principal) (any, error) {
	if !p.isAdmin() {
		return nil, errNotAllowed
	}
	s.community.mu.Lock()
	defer s.community.mu.Unlock()
	if s.community.apps != nil && time.Since(s.community.at) < 10*time.Minute {
		return map[string]any{"apps": s.community.apps, "source": s.communityURL()}, nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	list, err := fetchCommunity(ctx, s.communityURL())
	if err != nil {
		return nil, errf(http.StatusBadGateway, "the community catalogue couldn't be read: "+err.Error())
	}
	s.community.apps, s.community.at = list, time.Now()
	return map[string]any{"apps": list, "source": s.communityURL()}, nil
}

func (s *Server) communityURL() string {
	if s.cfg.CommunityIndex != "" {
		return s.cfg.CommunityIndex
	}
	return communityIndex
}

// fetchCommunity reads the catalogue, keeping only templates that pass the
// checks a custom app's own fields must.
func fetchCommunity(ctx context.Context, url string) ([]communityApp, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("it answered %s", resp.Status)
	}
	var idx struct {
		Apps []communityApp `json:"apps"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&idx); err != nil {
		return nil, fmt.Errorf("it isn't a catalogue: %v", err)
	}
	out := []communityApp{}
	for _, a := range idx.Apps {
		spec := apps.CustomSpec{Title: a.Title, Compose: a.Compose, Service: a.Service, Port: a.Port, Folders: a.Folders}
		if !communityNameRe.MatchString(a.Name) || spec.Check() != nil || (a.Homepage != "" && !homepageRe.MatchString(a.Homepage)) ||
			len(a.Description) > 400 || len(a.After) > 400 || len(a.Category) > 40 {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}
