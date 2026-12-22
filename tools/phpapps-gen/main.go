// Command phpapps-gen writes internal/phpapps/builds.go: the newest release
// of each one-click PHP app, from its official download, pinned to the
// SHA-256 of the file downloaded here. Run it from the repository's root
// before a release:
//
//	go run ./tools/phpapps-gen
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"go/format"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var client = &http.Client{Timeout: 5 * time.Minute}

func get(url string) []byte {
	for try := 0; ; try++ {
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("User-Agent", "project-own-phpapps-gen")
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

func sum(url string) string {
	h := sha256.Sum256(get(url))
	return hex.EncodeToString(h[:])
}

// newest picks the highest version among matches of re's first group.
func newest(page []byte, re *regexp.Regexp) string {
	var vs []string
	for _, m := range re.FindAllSubmatch(page, -1) {
		vs = append(vs, string(m[1]))
	}
	sort.Slice(vs, func(i, j int) bool { return less(vs[i], vs[j]) })
	if len(vs) == 0 {
		panic("no version found for " + re.String())
	}
	return vs[len(vs)-1]
}

func less(a, b string) bool {
	pa, pb := regexp.MustCompile(`\d+`).FindAllString(a, -1), regexp.MustCompile(`\d+`).FindAllString(b, -1)
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, _ := strconv.Atoi(pa[i])
		y, _ := strconv.Atoi(pb[i])
		if x != y {
			return x < y
		}
	}
	return len(pa) < len(pb) || (len(pa) == len(pb) && a < b)
}

type build struct{ App, Version, URL, SHA256 string }

func main() {
	var out []*build
	var downloads sync.WaitGroup
	add := func(app, version, url string) {
		fmt.Fprintln(os.Stderr, app, version, url)
		b := &build{App: app, Version: version, URL: url}
		out = append(out, b)
		downloads.Go(func() { b.SHA256 = sum(url) })
	}

	// WordPress, and wp-cli to install it.
	var wp struct {
		Offers []struct {
			Version  string `json:"version"`
			Download string `json:"download"`
			Response string `json:"response"`
		} `json:"offers"`
	}
	json.Unmarshal(get("https://api.wordpress.org/core/version-check/1.7/"), &wp)
	v := wp.Offers[0].Version
	add("wordpress", v, "https://wordpress.org/wordpress-"+v+".tar.gz")
	var rel struct {
		TagName string `json:"tag_name"`
	}
	json.Unmarshal(get("https://api.github.com/repos/wp-cli/wp-cli/releases/latest"), &rel)
	v = strings.TrimPrefix(rel.TagName, "v")
	add("wp-cli", v, "https://github.com/wp-cli/wp-cli/releases/download/v"+v+"/wp-cli-"+v+".phar")

	// Joomla: its GitHub releases carry the full package.
	var jr struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	json.Unmarshal(get("https://api.github.com/repos/joomla/joomla-cms/releases/latest"), &jr)
	for _, a := range jr.Assets {
		if strings.HasSuffix(a.Name, "-Stable-Full_Package.tar.gz") {
			add("joomla", jr.TagName, a.URL)
		}
	}

	// MediaWiki: the newest release in the newest series.
	// (A new series' folder can exist before its first stable release.)
	var all []string
	for _, m := range regexp.MustCompile(`href="(1\.\d+)/"`).FindAllSubmatch(get("https://releases.wikimedia.org/mediawiki/"), -1) {
		all = append(all, string(m[1]))
	}
	sort.Slice(all, func(i, j int) bool { return less(all[j], all[i]) })
	stable := regexp.MustCompile(`href="mediawiki-(1\.\d+\.\d+)\.tar\.gz"`)
	for _, series := range all {
		page := get("https://releases.wikimedia.org/mediawiki/" + series + "/")
		if stable.Match(page) {
			v = newest(page, stable)
			add("mediawiki", v, "https://releases.wikimedia.org/mediawiki/"+series+"/mediawiki-"+v+".tar.gz")
			break
		}
	}

	// Nextcloud.
	v = newest(get("https://download.nextcloud.com/server/releases/"), regexp.MustCompile(`href="nextcloud-(\d+\.\d+\.\d+)\.tar\.bz2"`))
	add("nextcloud", v, "https://download.nextcloud.com/server/releases/nextcloud-"+v+".tar.bz2")

	// Drupal, from its release history: the newest 11. Drupal 12 needs PHP 8.5
	// and keeps its public files in a web folder of its own, which the
	// installer doesn't place yet.
	var dr struct {
		Releases []struct {
			Version  string `xml:"version"`
			Download string `xml:"download_link"`
			Status   string `xml:"status"`
			Terms    []struct {
				Value string `xml:"value"`
			} `xml:"terms>term"`
		} `xml:"releases>release"`
	}
	xml.Unmarshal(get("https://updates.drupal.org/release-history/drupal/current"), &dr)
	for _, r := range dr.Releases {
		if r.Status == "published" && regexp.MustCompile(`^11\.\d+\.\d+$`).MatchString(r.Version) {
			add("drupal", r.Version, r.Download)
			break
		}
	}

	// Matomo.
	v = strings.TrimSpace(string(get("https://builds.matomo.org/LATEST")))
	add("matomo", v, "https://builds.matomo.org/matomo-"+v+".zip")

	// Venturi: each GitHub release carries venturi-X.Y.Z.zip.
	var vr struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	json.Unmarshal(get("https://api.github.com/repos/zaimzamzuri/venturi/releases/latest"), &vr)
	v = strings.TrimPrefix(vr.TagName, "v")
	for _, a := range vr.Assets {
		if a.Name == "venturi-"+v+".zip" {
			add("venturi", v, a.URL)
		}
	}

	downloads.Wait()
	var b bytes.Buffer
	fmt.Fprintf(&b, "// Code generated by go run ./tools/phpapps-gen on %s; DO NOT EDIT.\n\npackage phpapps\n\nvar builds = map[string]Build{\n", time.Now().UTC().Format("2006-01-02"))
	for _, x := range out {
		fmt.Fprintf(&b, "\t%q: {Version: %q, URL: %q, SHA256: %q},\n", x.App, x.Version, x.URL, x.SHA256)
	}
	b.WriteString("}\n")
	src, err := format.Source(b.Bytes())
	if err != nil {
		panic(err)
	}
	os.MkdirAll("internal/phpapps", 0o755)
	if err := os.WriteFile("internal/phpapps/builds.go", src, 0o644); err != nil {
		panic(err)
	}
	fmt.Println(len(out), "builds")
}
