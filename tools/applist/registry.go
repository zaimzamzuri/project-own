package main

// Asking Docker registries (Docker Hub, GitHub's and Codeberg's) which
// versions an image has, and the digest each tag points at. Only questions:
// no image is downloaded here.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/projectownhq/own/internal/applist"
)

type registry struct {
	host  string // where its API answers
	token string // where it hands out tokens to read public images, %s the image
}

var registries = map[string]registry{
	"docker.io":    {"registry-1.docker.io", "https://auth.docker.io/token?service=registry.docker.io&scope=repository:%s:pull"},
	"ghcr.io":      {"ghcr.io", "https://ghcr.io/token?service=ghcr.io&scope=repository:%s:pull"},
	"codeberg.org": {"codeberg.org", "https://codeberg.org/v2/token?service=container_registry&scope=repository:%s:pull"},
}

// image reads one image's tags and digests.
type image struct {
	name string // docker.io/n8nio/n8n
	host string
	repo string // n8nio/n8n
	auth string
}

func openImage(name string) (*image, error) {
	reg, repo, _ := strings.Cut(name, "/")
	r, ok := registries[reg]
	if !ok {
		return nil, fmt.Errorf("%s: a registry this tool doesn't know", name)
	}
	var t struct {
		Token string `json:"token"`
	}
	if err := getJSON(fmt.Sprintf(r.token, repo), &t); err != nil {
		return nil, err
	}
	if t.Token == "" {
		return nil, fmt.Errorf("%s: its registry gave no token", name)
	}
	return &image{name: name, host: r.host, repo: repo, auth: "Bearer " + t.Token}, nil
}

var nextRe = regexp.MustCompile(`<([^>]+)>;\s*rel="?next"?`)

// tags lists every tag the image has.
func (i *image) tags() ([]string, error) {
	var out []string
	url := "https://" + i.host + "/v2/" + i.repo + "/tags/list?n=1000"
	for range 60 {
		body, head, err := request(http.MethodGet, url, map[string]string{"Authorization": i.auth})
		if err != nil {
			return nil, err
		}
		var page struct {
			Tags []string `json:"tags"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("%s: its tags can't be read: %w", i.name, err)
		}
		out = append(out, page.Tags...)
		m := nextRe.FindStringSubmatch(head.Get("Link"))
		if m == nil {
			return out, nil
		}
		if url = m[1]; strings.HasPrefix(url, "/") {
			url = "https://" + i.host + url
		}
	}
	return nil, fmt.Errorf("%s: its list of tags never ends", i.name)
}

const manifestTypes = "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, " +
	"application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json"

var errNoTag = errors.New("no such tag")

// digest is what a tag points at now: for these images, the index that has
// one image for each processor.
func (i *image) digest(tag string) (string, error) {
	_, head, err := request(http.MethodHead, "https://"+i.host+"/v2/"+i.repo+"/manifests/"+tag,
		map[string]string{"Authorization": i.auth, "Accept": manifestTypes})
	if err != nil {
		var s statusError
		if errors.As(err, &s) && s.code == http.StatusNotFound {
			return "", errNoTag
		}
		return "", err
	}
	d := head.Get("Docker-Content-Digest")
	if !strings.HasPrefix(d, "sha256:") || len(d) != 71 {
		return "", fmt.Errorf("%s:%s has no digest", i.name, tag)
	}
	return d, nil
}

// processors lists the processors an image is built for ("amd64", "arm64").
func (i *image) processors(digest string) ([]string, error) {
	body, _, err := request(http.MethodGet, "https://"+i.host+"/v2/"+i.repo+"/manifests/"+digest,
		map[string]string{"Authorization": i.auth, "Accept": manifestTypes})
	if err != nil {
		return nil, err
	}
	var m struct {
		Manifests []struct {
			Platform struct {
				OS   string `json:"os"`
				Arch string `json:"architecture"`
			} `json:"platform"`
		} `json:"manifests"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	var out []string
	for _, x := range m.Manifests {
		if x.Platform.OS == "linux" && !slices.Contains(out, x.Platform.Arch) {
			out = append(out, x.Platform.Arch)
		}
	}
	if len(out) == 0 {
		out = []string{"amd64"} // a single image, not an index
	}
	return out, nil
}

// dockerApp is how one catalogue app's versions are told from its tags.
type dockerApp struct {
	// tag matches a version's tag; its first group is the version.
	tag *regexp.Regexp
	// stable is the tag its makers move to each stable version. The version
	// taken is the one it points at, so a pre-release tagged like a normal
	// version is left alone. Empty when they have no such tag, or build it
	// between versions too (Minecraft's): then it's the highest version.
	stable string
}

var dockerApps = map[string]dockerApp{
	"roundcube":         {tag: regexp.MustCompile(`^(\d+\.\d+\.\d+)-apache$`), stable: "latest-apache"},
	"minecraft-java":    {tag: regexp.MustCompile(`^(\d{4}\.\d+\.\d+)-java25$`)},
	"minecraft-bedrock": {tag: regexp.MustCompile(`^(\d{4}\.\d+\.\d+)$`)},
	"uptime-kuma":       {tag: regexp.MustCompile(`^(\d+\.\d+\.\d+)$`), stable: "2"},
	"vaultwarden":       {tag: regexp.MustCompile(`^(\d+\.\d+\.\d+)$`), stable: "latest"},
	"code-server":       {tag: regexp.MustCompile(`^(\d+\.\d+\.\d+)$`), stable: "latest"},
	"jellyfin":          {tag: regexp.MustCompile(`^(\d+\.\d+(?:\.\d+)?)$`), stable: "latest"},
	"n8n":               {tag: regexp.MustCompile(`^(\d+\.\d+\.\d+)$`), stable: "latest"},
	"forgejo":           {tag: regexp.MustCompile(`^(\d+\.\d+\.\d+)$`)},
	"nextcloud":         {tag: regexp.MustCompile(`^(\d+\.\d+\.\d+)-apache$`), stable: "apache"},
	"onlyoffice":        {tag: regexp.MustCompile(`^(\d+\.\d+\.\d+)$`), stable: "latest"},
	"paperless-ngx":     {tag: regexp.MustCompile(`^(\d+\.\d+\.\d+)$`), stable: "latest"},
	"immich":            {tag: regexp.MustCompile(`^v(\d+\.\d+\.\d+)$`), stable: "release"},
}

// newestTag picks the version its makers call stable now.
func (a dockerApp) newestTag(i *image) (tag, version, digest string, err error) {
	all, err := i.tags()
	if err != nil {
		return "", "", "", err
	}
	type tv struct{ tag, version string }
	var found []tv
	for _, t := range all {
		if m := a.tag.FindStringSubmatch(t); m != nil {
			found = append(found, tv{t, m[1]})
		}
	}
	sort.Slice(found, func(x, y int) bool { return applist.Newer(found[y].version, found[x].version) })
	if len(found) == 0 {
		return "", "", "", fmt.Errorf("%s: no version among its %d tags", i.name, len(all))
	}
	if a.stable == "" {
		d, err := i.digest(found[0].tag)
		return found[0].tag, found[0].version, d, err
	}
	want, err := i.digest(a.stable)
	if err != nil {
		return "", "", "", fmt.Errorf("%s:%s: %w", i.name, a.stable, err)
	}
	for _, f := range found[:min(len(found), 15)] {
		d, err := i.digest(f.tag)
		if err != nil {
			return "", "", "", err
		}
		if d == want {
			return f.tag, f.version, d, nil
		}
	}
	return "", "", "", fmt.Errorf("%s: none of its 15 newest versions (%s and before) is what its %q tag points at", i.name, found[0].version, a.stable)
}

// findDocker is an app's newest stable version, with every image it uses
// pinned to its digest.
func findDocker(app string) (applist.DockerBuild, error) {
	a := dockerApps[app]
	names := applist.DockerImages(app)
	b := applist.DockerBuild{Images: map[string]string{}}
	var tag string
	for n, name := range names {
		i, err := openImage(name)
		if err != nil {
			return b, err
		}
		var digest string
		if n == 0 {
			if tag, b.Version, digest, err = a.newestTag(i); err != nil {
				return b, err
			}
		} else if digest, err = i.digest(tag); err != nil { // its other images have the same tag
			return b, fmt.Errorf("%s:%s: %w", name, tag, err)
		}
		have, err := i.processors(digest)
		if err != nil {
			return b, err
		}
		for _, p := range arches {
			if !slices.Contains(have, p) {
				return b, fmt.Errorf("%s:%s has no image for %s processors (only %s)", name, tag, p, strings.Join(have, ", "))
			}
		}
		b.Images[name] = tag + "@" + digest
	}
	return b, nil
}
