package panel

// Deploying sites from Git: settings, deploys, rollback and webhooks.

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/projectownhq/own/internal/auth"
	"github.com/projectownhq/own/internal/helper"
	"github.com/projectownhq/own/internal/store"
)

// deployLocks makes deploys of the same site wait for each other.
var deployLocks sync.Map // site ID -> *sync.Mutex

func siteLock(id string) *sync.Mutex {
	m, _ := deployLocks.LoadOrStore(id, &sync.Mutex{})
	return m.(*sync.Mutex)
}

func (s *Server) deployView(r *http.Request, site *store.Site, p *principal) map[string]any {
	var d *store.Deploy
	s.store.View(func(st *store.State) {
		if x := st.DeployFor(site.ID); x != nil {
			c := *x
			c.History = append([]store.DeployRun(nil), x.History...)
			d = &c
		}
	})
	out := map[string]any{"connected": d != nil}
	if d == nil {
		return out
	}
	out["repo"], out["branch"], out["webDir"], out["build"], out["shared"], out["auto"] = d.Repo, d.Branch, d.WebDir, d.Build, d.Shared, d.Auto
	out["history"] = d.History
	if p.can(site.ID, store.LevelManage) {
		host := r.Host
		out["webhookUrl"] = "https://" + host + "/api/hooks/deploy/" + site.ID
		out["webhookSecret"] = d.HookSecret
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if resp, err := s.call(ctx, nil, "deploy.key", map[string]any{"site": toOLS(site)}); err == nil {
		var k map[string]string
		json.Unmarshal(resp.Result, &k)
		out["publicKey"] = k["publicKey"]
	}
	if resp, err := s.call(ctx, nil, "deploy.releases", map[string]any{"site": toOLS(site)}); err == nil {
		var rel helper.Releases
		json.Unmarshal(resp.Result, &rel)
		out["releases"] = rel
	}
	return out
}

func (s *Server) getDeploy(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelView)
	if err != nil {
		return nil, err
	}
	return s.deployView(r, site, p), nil
}

// setDeploy connects a site to a repository, or changes its settings.
func (s *Server) setDeploy(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	var a struct {
		Repo   string   `json:"repo"`
		Branch string   `json:"branch"`
		WebDir string   `json:"webDir"`
		Build  string   `json:"build"`
		Shared []string `json:"shared"`
		Auto   bool     `json:"auto"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	a.Repo, a.Branch = strings.TrimSpace(a.Repo), strings.TrimSpace(a.Branch)
	a.WebDir = strings.Trim(strings.TrimSpace(a.WebDir), "/")
	if a.Branch == "" {
		a.Branch = "main"
	}
	var shared []string
	for _, x := range a.Shared {
		if x = strings.Trim(strings.TrimSpace(x), "/"); x != "" {
			shared = append(shared, x)
		}
	}
	spec := helper.DeploySpec{Site: toOLS(site), Repo: a.Repo, Branch: a.Branch, WebDir: a.WebDir, Build: a.Build, Shared: shared}
	if err := helper.ValidateDeploy(spec); err != nil {
		return nil, errf(http.StatusBadRequest, err.Error())
	}
	err = s.store.Update(func(st *store.State) error {
		d := st.DeployFor(site.ID)
		if d == nil {
			d = &store.Deploy{SiteID: site.ID, HookSecret: auth.RandomString(24)}
			st.Deploys = append(st.Deploys, d)
		}
		d.Repo, d.Branch, d.WebDir, d.Build, d.Shared, d.Auto = a.Repo, a.Branch, a.WebDir, a.Build, shared, a.Auto
		return nil
	})
	s.audited(r, p, "deploy.set", site.Domain+": "+a.Repo+" "+a.Branch, err)
	if err != nil {
		return nil, err
	}
	return s.deployView(r, site, p), nil
}

func (s *Server) removeDeploy(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelManage)
	if err != nil {
		return nil, err
	}
	err = s.store.Update(func(st *store.State) error {
		for i, d := range st.Deploys {
			if d.SiteID == site.ID {
				st.Deploys = append(st.Deploys[:i], st.Deploys[i+1:]...)
				break
			}
		}
		return nil
	})
	s.audited(r, p, "deploy.remove", site.Domain, err)
	return s.deployView(r, site, p), err
}

// startDeploy runs a deploy as a job and records it in the site's history.
func (s *Server) startDeploy(site *store.Site, by, byUserID string, audit func(error)) (*Job, error) {
	var d store.Deploy
	found := false
	s.store.View(func(st *store.State) {
		if x := st.DeployFor(site.ID); x != nil {
			d, found = *x, true
		}
	})
	if !found {
		return nil, errf(http.StatusConflict, "connect a Git repository first")
	}
	spec := helper.DeploySpec{Site: toOLS(site), Repo: d.Repo, Branch: d.Branch, WebDir: d.WebDir, Build: d.Build, Shared: d.Shared}
	j := s.startJob("Deploy "+site.Domain, byUserID, func(ctx context.Context, j *Job) (any, error) {
		lock := siteLock(site.ID)
		lock.Lock()
		defer lock.Unlock()
		run := store.DeployRun{Started: time.Now().UTC(), By: by}
		resp, err := s.call(ctx, j, "deploy.run", spec)
		var res helper.DeployResult
		json.Unmarshal(resp.Result, &res)
		run.Finished, run.OK, run.Release, run.Commit, run.Message, run.Author = time.Now().UTC(), err == nil, res.Release, res.Commit, res.Message, res.Author
		if err != nil {
			run.Error = err.Error()
		}
		s.store.Update(func(st *store.State) error {
			if x := st.DeployFor(site.ID); x != nil {
				x.History = append([]store.DeployRun{run}, x.History...)
				if len(x.History) > 20 {
					x.History = x.History[:20]
				}
			}
			return nil
		})
		if audit != nil {
			audit(err)
		}
		return res, err
	})
	return j, nil
}

func (s *Server) runDeploy(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelDeploy)
	if err != nil {
		return nil, err
	}
	j, err := s.startDeploy(site, p.user.Username, p.user.ID, func(err error) { s.audited(r, p, "deploy.run", site.Domain, err) })
	if err != nil {
		return nil, err
	}
	return map[string]string{"job": j.ID}, nil
}

func (s *Server) rollbackDeploy(r *http.Request, p *principal) (any, error) {
	site, err := s.siteFor(r, p, store.LevelDeploy)
	if err != nil {
		return nil, err
	}
	var a struct {
		Release string `json:"release"`
	}
	if err := decodeBody(r, &a); err != nil {
		return nil, err
	}
	var web string
	s.store.View(func(st *store.State) {
		if d := st.DeployFor(site.ID); d != nil {
			web = d.WebDir
		}
	})
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	lock := siteLock(site.ID)
	lock.Lock()
	_, err = s.call(ctx, nil, "deploy.switch", map[string]any{"site": toOLS(site), "release": a.Release, "webDir": web})
	lock.Unlock()
	s.audited(r, p, "deploy.rollback", site.Domain+": "+a.Release, err)
	if err != nil {
		return nil, err
	}
	return s.deployView(r, site, p), nil
}

// deployHook answers webhooks from GitHub, GitLab, Gitea and Forgejo. It
// needs no sign-in: the request must carry the site's webhook secret (as an
// HMAC-SHA256 signature, or GitLab's token), and only a push to the
// connected branch deploys.
func (s *Server) deployHook(w http.ResponseWriter, r *http.Request) (any, error) {
	id := r.PathValue("id")
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		return nil, errf(http.StatusBadRequest, "couldn't read the request")
	}
	var site *store.Site
	var d store.Deploy
	s.store.View(func(st *store.State) {
		if x := st.SiteByID(id); x != nil && x.DeletedAt == nil {
			if dd := st.DeployFor(id); dd != nil {
				c := *x
				site, d = &c, *dd
			}
		}
	})
	if site == nil || !hookSigned(r, body, d.HookSecret) {
		s.audit.Add(store.Entry{Actor: "webhook", Via: "push", Action: "deploy.hook", Target: id, IP: clientIP(r), OK: false, Detail: "not signed with this site's secret"})
		return nil, errf(http.StatusForbidden, "the signature doesn't match this site's webhook secret")
	}
	if ev := r.Header.Get("X-GitHub-Event"); ev == "ping" {
		return map[string]string{"message": "pong: the webhook works"}, nil
	}
	var push struct {
		Ref string `json:"ref"`
	}
	json.Unmarshal(body, &push)
	if push.Ref != "refs/heads/"+d.Branch {
		return map[string]string{"message": "not the " + d.Branch + " branch; nothing to deploy"}, nil
	}
	if !d.Auto {
		return map[string]string{"message": "deploying on push is turned off for this site"}, nil
	}
	ip := clientIP(r)
	j, err := s.startDeploy(site, "push", "", func(err error) {
		s.audit.Add(store.Entry{Actor: "webhook", Via: "push", Action: "deploy.run", Target: site.Domain, IP: ip, OK: err == nil, Detail: errText(err)})
	})
	if err != nil {
		return nil, err
	}
	return map[string]string{"message": "deploying", "job": j.ID}, nil
}

func hookSigned(r *http.Request, body []byte, secret string) bool {
	if secret == "" {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	want := hex.EncodeToString(mac.Sum(nil))
	if sig := r.Header.Get("X-Hub-Signature-256"); sig != "" { // GitHub, Gitea, Forgejo
		return hmac.Equal([]byte(strings.TrimPrefix(sig, "sha256=")), []byte(want))
	}
	if sig := r.Header.Get("X-Gitea-Signature"); sig != "" {
		return hmac.Equal([]byte(sig), []byte(want))
	}
	if tok := r.Header.Get("X-Gitlab-Token"); tok != "" {
		return auth.SameHash(tok, secret)
	}
	return false
}
