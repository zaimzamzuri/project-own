// Command runtimes-gen writes internal/runtimes/builds.go: the runtime
// versions a site can choose (Node.js, Python, Ruby, Bun, Deno, Go, Java),
// each pinned to an official build (for Ruby, its official source, built on
// the server) and its published SHA-256, for amd64 and arm64. Run it from the repository's root before a release:
//
//	go run ./tools/runtimes-gen
//
// Sources: nodejs.org's release index and SHASUMS256.txt; Astral's
// python-build-standalone releases and their SHA256SUMS; Bun's and Deno's
// GitHub releases and their checksum files; go.dev's download list; and
// Adoptium's API for Eclipse Temurin (Java); ruby-lang.org's release list
// (_data/releases.yml in its website's repository) for Ruby.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"go/format"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var client = &http.Client{Timeout: 60 * time.Second}

func get(url string) []byte {
	for try := 0; ; try++ {
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("User-Agent", "project-own-runtimes-gen")
		if tok := os.Getenv("GITHUB_TOKEN"); tok != "" && strings.HasPrefix(url, "https://api.github.com/") {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := client.Do(req)
		if err == nil {
			b, rerr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == 200 && rerr == nil {
				return b
			}
			err = fmt.Errorf("%s: %s", url, resp.Status)
		}
		if try == 3 {
			panic(err)
		}
		time.Sleep(time.Duration(try+1) * 2 * time.Second)
	}
}

func getJSON(url string, v any) {
	if err := json.Unmarshal(get(url), v); err != nil {
		panic(fmt.Errorf("%s: %v", url, err))
	}
}

// sums reads a checksum list ("HASH  NAME" lines).
func sums(b []byte) map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && len(f[0]) == 64 {
			out[strings.TrimPrefix(f[1], "*")] = strings.ToLower(f[0])
		}
	}
	return out
}

type build struct {
	Runtime, Line, Version, Arch, URL, SHA256, Format string
	Strip                                             int
	Bin                                               string
}

var arches = []string{"amd64", "arm64"}

func node(out *[]build) {
	var idx []struct {
		Version string `json:"version"`
	}
	getJSON("https://nodejs.org/dist/index.json", &idx)
	for _, line := range []string{"20", "22", "24"} {
		var v string
		for _, r := range idx { // newest first
			if strings.HasPrefix(r.Version, "v"+line+".") {
				v = r.Version
				break
			}
		}
		if v == "" {
			panic("no Node.js " + line)
		}
		s := sums(get("https://nodejs.org/dist/" + v + "/SHASUMS256.txt"))
		for _, a := range arches {
			na := map[string]string{"amd64": "x64", "arm64": "arm64"}[a]
			file := "node-" + v + "-linux-" + na + ".tar.xz"
			*out = append(*out, build{"node", line, strings.TrimPrefix(v, "v"), a, "https://nodejs.org/dist/" + v + "/" + file, s[file], "tar.xz", 1, "bin"})
		}
	}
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

func python(out *[]build) {
	var rel ghRelease
	getJSON("https://api.github.com/repos/astral-sh/python-build-standalone/releases/latest", &rel)
	s := sums(get(rel.asset("SHA256SUMS")))
	re := regexp.MustCompile(`^cpython-(3\.(\d+)\.(\d+))\+\d+-(x86_64|aarch64)-unknown-linux-gnu-install_only\.tar\.gz$`)
	best := map[string]string{} // line+arch -> asset
	ver := map[string]string{}
	for _, a := range rel.Assets {
		m := re.FindStringSubmatch(a.Name)
		if m == nil {
			continue
		}
		line := "3." + m[2]
		arch := map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[m[4]]
		key := line + "/" + arch
		if old, ok := ver[key]; !ok || patch(m[1]) > patch(old) {
			ver[key], best[key] = m[1], a.Name
		}
	}
	for _, line := range []string{"3.11", "3.12", "3.13", "3.14"} {
		for _, a := range arches {
			name := best[line+"/"+a]
			if name == "" {
				panic("no Python " + line + " " + a)
			}
			*out = append(*out, build{"python", line, ver[line+"/"+a], a, rel.asset(name), s[name], "tar.gz", 1, "bin"})
		}
	}
}

func patch(v string) int {
	p := strings.Split(v, ".")
	n, _ := strconv.Atoi(p[len(p)-1])
	m, _ := strconv.Atoi(p[1])
	return m*1000 + n
}

func bun(out *[]build) {
	var rel ghRelease
	getJSON("https://api.github.com/repos/oven-sh/bun/releases/latest", &rel)
	s := sums(get(rel.asset("SHASUMS256.txt")))
	v := strings.TrimPrefix(rel.TagName, "bun-v")
	for _, a := range arches {
		name := map[string]string{"amd64": "bun-linux-x64.zip", "arm64": "bun-linux-aarch64.zip"}[a]
		*out = append(*out, build{"bun", strings.Split(v, ".")[0], v, a, rel.asset(name), s[name], "zip", 1, "."})
	}
}

func deno(out *[]build) {
	var rel ghRelease
	getJSON("https://api.github.com/repos/denoland/deno/releases/latest", &rel)
	v := strings.TrimPrefix(rel.TagName, "v")
	for _, a := range arches {
		name := map[string]string{"amd64": "deno-x86_64-unknown-linux-gnu.zip", "arm64": "deno-aarch64-unknown-linux-gnu.zip"}[a]
		sum := strings.Fields(string(get(rel.asset(name + ".sha256sum"))))[0]
		*out = append(*out, build{"deno", strings.Split(v, ".")[0], v, a, rel.asset(name), strings.ToLower(sum), "zip", 0, "."})
	}
}

func golang(out *[]build) {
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
	getJSON("https://go.dev/dl/?mode=json", &rels) // the two newest minor versions, newest first
	for _, r := range rels {
		if !r.Stable {
			continue
		}
		v := strings.TrimPrefix(r.Version, "go")
		line := strings.Join(strings.Split(v, ".")[:2], ".")
		for _, f := range r.Files {
			if f.OS == "linux" && f.Kind == "archive" && (f.Arch == "amd64" || f.Arch == "arm64") {
				*out = append(*out, build{"go", line, v, f.Arch, "https://go.dev/dl/" + f.Filename, f.SHA256, "tar.gz", 1, "bin"})
			}
		}
	}
}

func java(out *[]build) {
	for _, line := range []string{"17", "21", "25"} {
		for _, a := range arches {
			aa := map[string]string{"amd64": "x64", "arm64": "aarch64"}[a]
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
			getJSON("https://api.adoptium.net/v3/assets/latest/"+line+"/hotspot?architecture="+aa+"&image_type=jdk&os=linux&vendor=eclipse", &res)
			if len(res) == 0 {
				panic("no Java " + line)
			}
			r := res[0]
			*out = append(*out, build{"java", line, r.Version.OpenJDK, a, r.Binary.Package.Link, strings.ToLower(r.Binary.Package.Checksum), "tar.gz", 1, "bin"})
		}
	}
}

// ruby: the newest release of each line that's still looked after, as
// ruby-lang.org lists it: the gzip source and its SHA-256. The source is the
// same for both processors.
func ruby(out *[]build) {
	data := string(get("https://raw.githubusercontent.com/ruby/www.ruby-lang.org/master/_data/releases.yml"))
	newest := map[string][3]string{} // line -> version, url, sha256
	release := regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
	for _, entry := range strings.Split(data, "\n- version: ")[1:] {
		lines := strings.Split(entry, "\n")
		v := strings.TrimSpace(lines[0])
		if !release.MatchString(v) {
			continue // previews and release candidates
		}
		line := v[:strings.LastIndex(v, ".")]
		if line != "3.3" && line != "3.4" && line != "4.0" {
			continue
		}
		var url, sum, section string
		for _, l := range lines[1:] {
			t := strings.TrimSpace(l)
			if strings.HasSuffix(t, ":") && !strings.Contains(t, " ") {
				section = strings.TrimSuffix(t, ":")
				continue
			}
			if k, val, ok := strings.Cut(t, ":"); ok && k == "gz" {
				switch section {
				case "url":
					url = strings.TrimSpace(val)
				case "sha256":
					sum = strings.TrimSpace(val)
				}
			}
		}
		if old, ok := newest[line]; url != "" && sum != "" && (!ok || patch(v) > patch(old[0])) {
			newest[line] = [3]string{v, url, sum}
		}
	}
	for _, line := range []string{"3.3", "3.4", "4.0"} {
		r, ok := newest[line]
		if !ok {
			panic("no Ruby " + line)
		}
		for _, a := range arches {
			*out = append(*out, build{"ruby", line, r[0], a, r[1], r[2], "source", 1, "bin"})
		}
	}
}

func main() {
	var all []build
	for _, f := range []func(*[]build){node, python, ruby, bun, deno, golang, java} {
		f(&all)
	}
	hex := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, b := range all {
		if !hex.MatchString(b.SHA256) || !strings.HasPrefix(b.URL, "https://") {
			panic(fmt.Sprintf("no checksum or URL for %s %s %s", b.Runtime, b.Version, b.Arch))
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Runtime != all[j].Runtime {
			return all[i].Runtime < all[j].Runtime
		}
		return all[i].Line < all[j].Line
	})
	var b bytes.Buffer
	fmt.Fprintf(&b, "// Code generated by go run ./tools/runtimes-gen on %s; DO NOT EDIT.\n\npackage runtimes\n\nvar builds = []Build{\n", time.Now().UTC().Format("2006-01-02"))
	for _, x := range all {
		fmt.Fprintf(&b, "\t{Runtime: %q, Line: %q, Version: %q, Arch: %q, URL: %q, SHA256: %q, Format: %q, Strip: %d, Bin: %q},\n",
			x.Runtime, x.Line, x.Version, x.Arch, x.URL, x.SHA256, x.Format, x.Strip, x.Bin)
	}
	b.WriteString("}\n")
	src, err := format.Source(b.Bytes())
	if err != nil {
		panic(err)
	}
	os.MkdirAll("internal/runtimes", 0o755)
	if err := os.WriteFile("internal/runtimes/builds.go", src, 0o644); err != nil {
		panic(err)
	}
	fmt.Println(len(all), "builds")
}
