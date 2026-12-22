package main

// Where each app's newest version is found: its makers' own release list,
// and nothing else.

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/applist"
)

var client = &http.Client{Timeout: 10 * time.Minute}

type statusError struct {
	code int
	url  string
}

func (s statusError) Error() string { return fmt.Sprintf("%s answered %d", s.url, s.code) }

// request asks an address, again after a moment when it's busy or breaks off.
func request(method, url string, head map[string]string) ([]byte, http.Header, error) {
	var err error
	for try := range 4 {
		if try > 0 {
			time.Sleep(time.Duration(try*try) * 2 * time.Second)
		}
		var req *http.Request
		if req, err = http.NewRequest(method, url, nil); err != nil {
			return nil, nil, err
		}
		req.Header.Set("User-Agent", "Project-OWN (+https://github.com/zaimzamzuri/project-own)")
		if tok := os.Getenv("GITHUB_TOKEN"); tok != "" && strings.HasPrefix(url, "https://api.github.com/") {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		for k, v := range head {
			req.Header.Set(k, v)
		}
		var resp *http.Response
		if resp, err = client.Do(req); err != nil {
			continue
		}
		var b []byte
		b, err = io.ReadAll(io.LimitReader(resp.Body, 1<<30))
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK && err == nil {
			return b, resp.Header, nil
		}
		if err == nil {
			err = statusError{resp.StatusCode, url}
			if resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
				return nil, nil, err
			}
		}
	}
	return nil, nil, err
}

func get(url string) ([]byte, error) {
	b, _, err := request(http.MethodGet, url, nil)
	return b, err
}

func getJSON(url string, v any) error {
	b, err := get(url)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", url, err)
	}
	return nil
}

// --- PHP apps ---

// release is a PHP app's newest version, before it's downloaded.
type release struct {
	version, url string
	sha256       string // as its makers publish it, when they do
}

type phpApp struct {
	newest func() (release, error)
	// The file inside the download that says the oldest PHP it takes, and
	// how: a version (8.3.0), or a PHP_VERSION_ID (80300).
	phpFile string
	phpRe   *regexp.Regexp
}

var phpApps = map[string]phpApp{
	"wordpress": {newest: wordpress, phpFile: "wp-includes/version.php", phpRe: regexp.MustCompile(`\$required_php_version\s*=\s*'([\d.]+)'`)},
	"wp-cli":    {newest: func() (release, error) { return github("wp-cli/wp-cli", "v", "wp-cli-{v}.phar") }},
	"joomla": {newest: func() (release, error) {
		return github("joomla/joomla-cms", "", "Joomla_{v}-Stable-Full_Package.tar.gz")
	},
		phpFile: "index.php", phpRe: regexp.MustCompile(`'JOOMLA_MINIMUM_PHP',\s*'([\d.]+)'`)},
	"mediawiki": {newest: mediawiki, phpFile: "composer.json", phpRe: regexp.MustCompile(`"php":\s*">=\s*([\d.]+)`)},
	"nextcloud": {newest: nextcloud, phpFile: "lib/versioncheck.php", phpRe: regexp.MustCompile(`PHP_VERSION_ID\s*<\s*(\d{5})`)},
	"drupal":    {newest: drupal, phpFile: "core/lib/Drupal.php", phpRe: regexp.MustCompile(`const MINIMUM_PHP\s*=\s*'([\d.]+)'`)},
	"matomo":    {newest: matomo, phpFile: "core/testMinimumPhpVersion.php", phpRe: regexp.MustCompile(`minimumPHPVersion\s*=\s*'([\d.]+)'`)},
	"venturi": {newest: func() (release, error) { return github("zaimzamzuri/venturi", "v", "venturi-{v}.zip") },
		phpFile: "app/boot.php", phpRe: regexp.MustCompile(`PHP_VERSION_ID\s*<\s*(\d{5})`)},
}

// github is the newest release of a repository, from the asset whose name
// is given ({v} is the version).
func github(repo, prefix, asset string) (release, error) {
	var rel struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := getJSON("https://api.github.com/repos/"+repo+"/releases/latest", &rel); err != nil {
		return release{}, err
	}
	v := strings.TrimPrefix(rel.TagName, prefix)
	for _, a := range rel.Assets {
		if a.Name == strings.ReplaceAll(asset, "{v}", v) {
			return release{v, a.URL, strings.TrimPrefix(a.Digest, "sha256:")}, nil
		}
	}
	return release{}, fmt.Errorf("%s %s has no %s", repo, rel.TagName, asset)
}

func wordpress() (release, error) {
	var wp struct {
		Offers []struct {
			Version string `json:"version"`
		} `json:"offers"`
	}
	if err := getJSON("https://api.wordpress.org/core/version-check/1.7/", &wp); err != nil {
		return release{}, err
	}
	if len(wp.Offers) == 0 {
		return release{}, errors.New("WordPress offers no version")
	}
	v := wp.Offers[0].Version
	return release{version: v, url: "https://wordpress.org/wordpress-" + v + ".tar.gz"}, nil
}

// newestOf is the highest version among re's first groups in a page.
func newestOf(page []byte, re *regexp.Regexp) string {
	best := ""
	for _, m := range re.FindAllSubmatch(page, -1) {
		if v := string(m[1]); best == "" || applist.Newer(best, v) {
			best = v
		}
	}
	return best
}

// mediawiki is the newest release of the newest series. (A new series'
// folder can be there before its first stable release.)
func mediawiki() (release, error) {
	const base = "https://releases.wikimedia.org/mediawiki/"
	page, err := get(base)
	if err != nil {
		return release{}, err
	}
	var series []string
	for _, m := range regexp.MustCompile(`href="(1\.\d+)/"`).FindAllSubmatch(page, -1) {
		series = append(series, string(m[1]))
	}
	sort.Slice(series, func(i, j int) bool { return applist.Newer(series[j], series[i]) })
	for _, s := range series[:min(len(series), 3)] {
		page, err := get(base + s + "/")
		if err != nil {
			return release{}, err
		}
		if v := newestOf(page, regexp.MustCompile(`href="mediawiki-(1\.\d+\.\d+)\.tar\.gz"`)); v != "" {
			return release{version: v, url: base + s + "/mediawiki-" + v + ".tar.gz"}, nil
		}
	}
	return release{}, errors.New("no stable MediaWiki in its three newest series")
}

func nextcloud() (release, error) {
	const base = "https://download.nextcloud.com/server/releases/"
	page, err := get(base)
	if err != nil {
		return release{}, err
	}
	v := newestOf(page, regexp.MustCompile(`href="nextcloud-(\d+\.\d+\.\d+)\.tar\.bz2"`))
	if v == "" {
		return release{}, errors.New("no version on Nextcloud's download page")
	}
	r := release{version: v, url: base + "nextcloud-" + v + ".tar.bz2"}
	sum, err := get(r.url + ".sha256")
	if err != nil {
		return release{}, err
	}
	if f := strings.Fields(string(sum)); len(f) > 0 {
		r.sha256 = strings.ToLower(f[0])
	}
	return r, nil
}

// drupal is the newest 11, from its release history. Drupal 12 needs PHP 8.5
// and keeps its public files in a web folder of its own, which the
// installer doesn't place yet.
func drupal() (release, error) {
	page, err := get("https://updates.drupal.org/release-history/drupal/current")
	if err != nil {
		return release{}, err
	}
	var h struct {
		Releases []struct {
			Version  string `xml:"version"`
			Download string `xml:"download_link"`
			Status   string `xml:"status"`
		} `xml:"releases>release"`
	}
	if err := xml.Unmarshal(page, &h); err != nil {
		return release{}, err
	}
	stable := regexp.MustCompile(`^11\.\d+\.\d+$`)
	var best release
	for _, r := range h.Releases {
		if r.Status == "published" && stable.MatchString(r.Version) && (best.version == "" || applist.Newer(best.version, r.Version)) {
			best = release{version: r.Version, url: r.Download}
		}
	}
	if best.version == "" {
		return release{}, errors.New("no Drupal 11 in its release history")
	}
	return best, nil
}

func matomo() (release, error) {
	b, err := get("https://builds.matomo.org/LATEST")
	if err != nil {
		return release{}, err
	}
	v := strings.TrimSpace(string(b))
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(v) {
		return release{}, fmt.Errorf("Matomo's newest version is %q", v)
	}
	return release{version: v, url: "https://builds.matomo.org/matomo-" + v + ".zip"}, nil
}

// findPHP is an app's newest release: downloaded, checked against its
// makers' own SHA-256 where they publish one, and read for the oldest PHP
// it takes. When it's the version the list has already, nothing is
// downloaded and that entry is returned as it is.
func findPHP(app string, listed applist.PHPBuild) (applist.PHPBuild, error) {
	a := phpApps[app]
	r, err := a.newest()
	if err != nil {
		return applist.PHPBuild{}, err
	}
	if r.version == listed.Version {
		if r.sha256 != "" && r.sha256 != listed.SHA256 {
			return applist.PHPBuild{}, fmt.Errorf("%s's download has changed since it was listed", r.version)
		}
		return listed, nil
	}
	file, err := get(r.url)
	if err != nil {
		return applist.PHPBuild{}, err
	}
	h := sha256.Sum256(file)
	b := applist.PHPBuild{Version: r.version, URL: r.url, SHA256: hex.EncodeToString(h[:])}
	if r.sha256 != "" && r.sha256 != b.SHA256 {
		return b, fmt.Errorf("%s doesn't match the SHA-256 its makers publish", r.url)
	}
	if a.phpFile != "" {
		if b.MinPHP, err = minPHP(r.url, file, a.phpFile, a.phpRe); err != nil {
			return b, fmt.Errorf("%s: %w", r.url, err)
		}
	}
	return b, nil
}

// minPHP reads the oldest PHP an app takes from the file in its download
// that says so, as "8.3".
func minPHP(name string, archive []byte, file string, re *regexp.Regexp) (string, error) {
	text, err := fromArchive(name, archive, file)
	if err != nil {
		return "", err
	}
	m := re.FindSubmatch(text)
	if m == nil {
		return "", fmt.Errorf("its %s doesn't say which PHP it needs", file)
	}
	v := string(m[1])
	if !strings.Contains(v, ".") { // 80300
		n, _ := strconv.Atoi(v)
		return fmt.Sprintf("%d.%d", n/10000, n/100%100), nil
	}
	p := strings.Split(v, ".")
	return p[0] + "." + p[1], nil
}

// fromArchive reads one file of a download, at its top or in the one folder
// everything in it is under.
func fromArchive(name string, archive []byte, file string) ([]byte, error) {
	is := func(n string) bool {
		n = strings.TrimPrefix(n, "./")
		_, rest, _ := strings.Cut(n, "/")
		return n == file || rest == file
	}
	missing := fmt.Errorf("there's no %s in it", file)
	if strings.HasSuffix(name, ".zip") {
		z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, err
		}
		for _, f := range z.File {
			if is(f.Name) {
				r, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer r.Close()
				return io.ReadAll(io.LimitReader(r, 4<<20))
			}
		}
		return nil, missing
	}
	var r io.Reader = bytes.NewReader(archive)
	if strings.HasSuffix(name, ".bz2") {
		r = bzip2.NewReader(r)
	} else {
		g, err := gzip.NewReader(r)
		if err != nil {
			return nil, err
		}
		r = g
	}
	t := tar.NewReader(r)
	for {
		h, err := t.Next()
		if err == io.EOF {
			return nil, missing
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeReg && is(h.Name) {
			return io.ReadAll(io.LimitReader(t, 4<<20))
		}
	}
}

// --- languages ---

var arches = []string{"amd64", "arm64"}

// languages are the finders of each language's versions: the newest of every
// line its makers look after, for both processors.
var languages = map[string]func() ([]applist.RuntimeBuild, error){
	"node": node, "python": python, "ruby": ruby, "bun": bun, "deno": deno, "go": golang, "java": java,
}

// sums reads a checksum list ("HASH  NAME" lines).
func sums(b []byte) map[string]string {
	out := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) == 2 && len(f[0]) == 64 {
			out[strings.TrimPrefix(f[1], "*")] = strings.ToLower(f[0])
		}
	}
	return out
}

// node: every long-term support line from 20 on, as nodejs.org's index has
// them.
func node() ([]applist.RuntimeBuild, error) {
	var idx []struct {
		Version string `json:"version"`
		LTS     any    `json:"lts"` // false, or the line's name
	}
	if err := getJSON("https://nodejs.org/dist/index.json", &idx); err != nil {
		return nil, err
	}
	newest := map[int]string{}
	for _, r := range idx {
		v := strings.TrimPrefix(r.Version, "v")
		line := applist.Major(v)
		if _, lts := r.LTS.(string); lts && line >= 20 && (newest[line] == "" || applist.Newer(newest[line], v)) {
			newest[line] = v
		}
	}
	var out []applist.RuntimeBuild
	for line, v := range newest {
		b, err := get("https://nodejs.org/dist/v" + v + "/SHASUMS256.txt")
		if err != nil {
			return nil, err
		}
		s := sums(b)
		for arch, name := range map[string]string{"amd64": "x64", "arm64": "arm64"} {
			file := "node-v" + v + "-linux-" + name + ".tar.xz"
			out = append(out, applist.RuntimeBuild{Runtime: "node", Line: strconv.Itoa(line), Version: v, Arch: arch,
				URL: "https://nodejs.org/dist/v" + v + "/" + file, SHA256: s[file], Format: "tar.xz", Strip: 1, Bin: "bin"})
		}
	}
	return out, nil
}

type ghRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

func (r ghRelease) asset(name string) string {
	for _, a := range r.Assets {
		if a.Name == name {
			return a.URL
		}
	}
	return ""
}

// python: every finished 3.x from 3.11 on in Astral's newest set of builds
// (previews have names like 3.15.0a3, which don't match).
func python() ([]applist.RuntimeBuild, error) {
	var rel ghRelease
	if err := getJSON("https://api.github.com/repos/astral-sh/python-build-standalone/releases/latest", &rel); err != nil {
		return nil, err
	}
	b, err := get(rel.asset("SHA256SUMS"))
	if err != nil {
		return nil, err
	}
	s := sums(b)
	re := regexp.MustCompile(`^cpython-(3\.(\d+)\.\d+)\+\d+-(x86_64|aarch64)-unknown-linux-gnu-install_only\.tar\.gz$`)
	newest := map[string]applist.RuntimeBuild{}
	for _, a := range rel.Assets {
		m := re.FindStringSubmatch(a.Name)
		if m == nil {
			continue
		}
		if n, _ := strconv.Atoi(m[2]); n < 11 {
			continue
		}
		arch := map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[m[3]]
		key := m[2] + arch
		if old, ok := newest[key]; !ok || applist.Newer(old.Version, m[1]) {
			newest[key] = applist.RuntimeBuild{Runtime: "python", Line: "3." + m[2], Version: m[1], Arch: arch,
				URL: a.URL, SHA256: s[a.Name], Format: "tar.gz", Strip: 1, Bin: "bin"}
		}
	}
	return values(newest), nil
}

func values(m map[string]applist.RuntimeBuild) []applist.RuntimeBuild {
	out := make([]applist.RuntimeBuild, 0, len(m))
	for _, b := range m {
		out = append(out, b)
	}
	return out
}

func bun() ([]applist.RuntimeBuild, error) {
	var rel ghRelease
	if err := getJSON("https://api.github.com/repos/oven-sh/bun/releases/latest", &rel); err != nil {
		return nil, err
	}
	b, err := get(rel.asset("SHASUMS256.txt"))
	if err != nil {
		return nil, err
	}
	s, v := sums(b), strings.TrimPrefix(rel.TagName, "bun-v")
	var out []applist.RuntimeBuild
	for arch, name := range map[string]string{"amd64": "bun-linux-x64.zip", "arm64": "bun-linux-aarch64.zip"} {
		out = append(out, applist.RuntimeBuild{Runtime: "bun", Line: strconv.Itoa(applist.Major(v)), Version: v, Arch: arch,
			URL: rel.asset(name), SHA256: s[name], Format: "zip", Strip: 1, Bin: "."})
	}
	return out, nil
}

func deno() ([]applist.RuntimeBuild, error) {
	var rel ghRelease
	if err := getJSON("https://api.github.com/repos/denoland/deno/releases/latest", &rel); err != nil {
		return nil, err
	}
	v := strings.TrimPrefix(rel.TagName, "v")
	var out []applist.RuntimeBuild
	for arch, name := range map[string]string{"amd64": "deno-x86_64-unknown-linux-gnu.zip", "arm64": "deno-aarch64-unknown-linux-gnu.zip"} {
		b, err := get(rel.asset(name + ".sha256sum"))
		if err != nil {
			return nil, err
		}
		f := strings.Fields(string(b))
		if len(f) == 0 {
			return nil, fmt.Errorf("Deno %s has no checksum for %s", v, arch)
		}
		out = append(out, applist.RuntimeBuild{Runtime: "deno", Line: strconv.Itoa(applist.Major(v)), Version: v, Arch: arch,
			URL: rel.asset(name), SHA256: strings.ToLower(f[0]), Format: "zip", Strip: 0, Bin: "."})
	}
	return out, nil
}

// golang: the two minor versions its makers look after.
func golang() ([]applist.RuntimeBuild, error) {
	var rels []struct {
		Version string `json:"version"`
		Stable  bool   `json:"stable"`
		Files   []struct {
			Filename string `json:"filename"`
			OS       string `json:"os"`
			Arch     string `json:"arch"`
			Kind     string `json:"kind"`
			SHA256   string `json:"sha256"`
		} `json:"files"`
	}
	if err := getJSON("https://go.dev/dl/?mode=json", &rels); err != nil {
		return nil, err
	}
	var out []applist.RuntimeBuild
	for _, r := range rels {
		v := strings.TrimPrefix(r.Version, "go")
		p := strings.Split(v, ".")
		if !r.Stable || len(p) < 2 {
			continue
		}
		for _, f := range r.Files {
			if f.OS == "linux" && f.Kind == "archive" && slices.Contains(arches, f.Arch) {
				out = append(out, applist.RuntimeBuild{Runtime: "go", Line: p[0] + "." + p[1], Version: v, Arch: f.Arch,
					URL: "https://go.dev/dl/" + f.Filename, SHA256: f.SHA256, Format: "tar.gz", Strip: 1, Bin: "bin"})
			}
		}
	}
	return out, nil
}

// java: Eclipse Temurin, every long-term support line from 17 on.
func java() ([]applist.RuntimeBuild, error) {
	var lines struct {
		LTS []int `json:"available_lts_releases"`
	}
	if err := getJSON("https://api.adoptium.net/v3/info/available_releases", &lines); err != nil {
		return nil, err
	}
	var out []applist.RuntimeBuild
	for _, line := range lines.LTS {
		if line < 17 {
			continue
		}
		for arch, name := range map[string]string{"amd64": "x64", "arm64": "aarch64"} {
			var res []struct {
				Binary struct {
					Package struct {
						Link     string `json:"link"`
						Checksum string `json:"checksum"`
					} `json:"package"`
				} `json:"binary"`
				Version struct {
					OpenJDK string `json:"openjdk_version"`
				} `json:"version"`
			}
			if err := getJSON(fmt.Sprintf("https://api.adoptium.net/v3/assets/latest/%d/hotspot?architecture=%s&image_type=jdk&os=linux&vendor=eclipse", line, name), &res); err != nil {
				return nil, err
			}
			if len(res) == 0 {
				return nil, fmt.Errorf("no Java %d for %s", line, arch)
			}
			out = append(out, applist.RuntimeBuild{Runtime: "java", Line: strconv.Itoa(line), Version: res[0].Version.OpenJDK, Arch: arch,
				URL: res[0].Binary.Package.Link, SHA256: strings.ToLower(res[0].Binary.Package.Checksum), Format: "tar.gz", Strip: 1, Bin: "bin"})
		}
	}
	return out, nil
}

// ruby: the newest release of each line from 3.3 on, as ruby-lang.org lists
// them: the gzip source, the same for both processors, and its SHA-256.
func ruby() ([]applist.RuntimeBuild, error) {
	page, err := get("https://raw.githubusercontent.com/ruby/www.ruby-lang.org/master/_data/releases.yml")
	if err != nil {
		return nil, err
	}
	finished := regexp.MustCompile(`^(\d+\.\d+)\.\d+$`) // not previews, nor release candidates
	newest := map[string]applist.RuntimeBuild{}
	for _, entry := range strings.Split("\n"+string(page), "\n- version: ")[1:] {
		lines := strings.Split(entry, "\n")
		m := finished.FindStringSubmatch(strings.TrimSpace(lines[0]))
		if m == nil || applist.Newer(m[1], "3.3") {
			continue
		}
		var url, sum, section string
		for _, l := range lines[1:] {
			t := strings.TrimSpace(l)
			if strings.HasSuffix(t, ":") && !strings.Contains(t, " ") {
				section = strings.TrimSuffix(t, ":")
				continue
			}
			if k, v, ok := strings.Cut(t, ":"); ok && k == "gz" {
				switch section {
				case "url":
					url = strings.TrimSpace(v)
				case "sha256":
					sum = strings.TrimSpace(v)
				}
			}
		}
		if old, ok := newest[m[1]]; url != "" && sum != "" && (!ok || applist.Newer(old.Version, m[0])) {
			newest[m[1]] = applist.RuntimeBuild{Runtime: "ruby", Line: m[1], Version: m[0], URL: url, SHA256: sum, Format: "source", Strip: 1, Bin: "bin"}
		}
	}
	var out []applist.RuntimeBuild
	for _, b := range newest {
		for _, a := range arches {
			b.Arch = a
			out = append(out, b)
		}
	}
	return out, nil
}
