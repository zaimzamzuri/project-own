// Package applist is the list of versions Project OWN installs of other
// people's software: the one-click PHP apps, the Docker apps and the
// language versions, each pinned to the SHA-256 of its official download (or
// the digest of its Docker image).
//
// One list is built into the program (builtin.json). A newer one can take
// its place between Project OWN's own releases: a workflow on GitHub
// (.github/workflows/app-list.yml) looks for new versions, installs each on
// a fresh server to see that it works, and signs the list with a key only it
// holds. A server fetches it when someone installs or updates something or
// checks for updates (and daily, if the owner turned that on), checks the
// signature against the public key built in here, and refuses a list that
// isn't newer than the one it has, so an old one can't be played back.
//
// What a list can do is kept small on purpose. It can only choose versions
// of apps this Project OWN already knows, only from each app's own official
// download address or Docker image, and only with a checksum. Even someone
// who had the key couldn't point a server anywhere else with it.
package applist

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// URL is where the newest signed list is published.
const URL = "https://github.com/zaimzamzuri/project-own/releases/download/app-list/app-list.txt"

// MaxSize is more than a list ever is.
const MaxSize = 1 << 20

// The lists a server keeps, both in a folder only root can write to: the
// signed one, and one of the server owner's own, which goes over it (see
// Own). Tests point these elsewhere.
var (
	SignedFile = "/etc/own/app-list.txt"
	OwnFile    = "/etc/own/app-list.json"
)

// Program is this program's version (main sets it): a build that needs a
// newer Project OWN than this one is left out.
var Program = ""

// List is the versions of everything Project OWN installs that other people
// make, newest first for each app.
type List struct {
	Made     time.Time                `json:"made"`
	PHP      map[string][]PHPBuild    `json:"php,omitempty"`
	Docker   map[string][]DockerBuild `json:"docker,omitempty"`
	Runtimes []RuntimeBuild           `json:"runtimes,omitempty"`
	// SafeFrom is, for an app with a security problem known in older
	// versions, the first version without it.
	SafeFrom map[string]string `json:"safeFrom,omitempty"`
}

// PHPBuild is one version of a one-click PHP app (or of wp-cli, which
// installs WordPress).
type PHPBuild struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	MinPHP  string `json:"minPhp,omitempty"`
	MinOwn  string `json:"minOwn,omitempty"` // needs this Project OWN or newer
}

// DockerBuild is one version of a Docker app: for each of its images that
// the list decides, its tag and digest ("3.8.0@sha256:...").
type DockerBuild struct {
	Version string            `json:"version"`
	Images  map[string]string `json:"images"`
	MinOwn  string            `json:"minOwn,omitempty"`
}

// RuntimeBuild is one version of a language for one processor.
type RuntimeBuild struct {
	Runtime string `json:"runtime"` // node, python, ruby, bun, deno, go, java
	Line    string `json:"line"`    // what a site chooses: 22, 3.13, 1.25
	Version string `json:"version"`
	Arch    string `json:"arch"` // amd64, arm64
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Format  string `json:"format"` // tar.gz, tar.xz, zip, or source
	Strip   int    `json:"strip"`
	Bin     string `json:"bin"`
	MinOwn  string `json:"minOwn,omitempty"`
}

// Where each app's downloads come from. A signed list's downloads must be
// under these addresses, and its images must have these names.
var (
	phpFrom = map[string]string{
		"wordpress": "https://wordpress.org/",
		"wp-cli":    "https://github.com/wp-cli/wp-cli/releases/download/",
		"joomla":    "https://github.com/joomla/joomla-cms/releases/download/",
		"mediawiki": "https://releases.wikimedia.org/mediawiki/",
		"nextcloud": "https://download.nextcloud.com/server/releases/",
		"drupal":    "https://ftp.drupal.org/files/projects/",
		"matomo":    "https://builds.matomo.org/",
		"venturi":   "https://github.com/zaimzamzuri/venturi/releases/download/",
	}
	runtimeFrom = map[string]string{
		"node":   "https://nodejs.org/dist/",
		"python": "https://github.com/astral-sh/python-build-standalone/releases/download/",
		"ruby":   "https://cache.ruby-lang.org/pub/ruby/",
		"bun":    "https://github.com/oven-sh/bun/releases/download/",
		"deno":   "https://github.com/denoland/deno/releases/download/",
		"go":     "https://go.dev/dl/",
		"java":   "https://github.com/adoptium/",
	}
	// The images whose version the list decides. An app's other images (its
	// database, its queue) stay as its catalogue entry has them.
	dockerImages = map[string][]string{
		"roundcube":         {"docker.io/roundcube/roundcubemail"},
		"minecraft-java":    {"docker.io/itzg/minecraft-server"},
		"minecraft-bedrock": {"docker.io/itzg/minecraft-bedrock-server"},
		"uptime-kuma":       {"docker.io/louislam/uptime-kuma"},
		"vaultwarden":       {"docker.io/vaultwarden/server"},
		"code-server":       {"docker.io/codercom/code-server"},
		"jellyfin":          {"docker.io/jellyfin/jellyfin"},
		"n8n":               {"docker.io/n8nio/n8n"},
		"forgejo":           {"codeberg.org/forgejo/forgejo"},
		"nextcloud":         {"docker.io/library/nextcloud"},
		"onlyoffice":        {"docker.io/onlyoffice/documentserver"},
		"paperless-ngx":     {"ghcr.io/paperless-ngx/paperless-ngx"},
		"immich":            {"ghcr.io/immich-app/immich-server", "ghcr.io/immich-app/immich-machine-learning"},
	}
)

// stepMajor are the Docker apps that can't skip a major version when they
// update: from 34, Nextcloud goes to 35 before 36.
var stepMajor = map[string]bool{"nextcloud": true}

// StepMajor says whether an app has to go through every major version.
func StepMajor(app string) bool { return stepMajor[app] }

// DockerImages are the images of an app whose version the list decides.
func DockerImages(app string) []string { return slices.Clone(dockerImages[app]) }

var (
	versionRe = regexp.MustCompile(`^[0-9][0-9A-Za-z.+-]{0,40}$`)
	plainRe   = regexp.MustCompile(`^[0-9]+(\.[0-9]+){1,2}$`) // 8.3, 0.32.0
	lineRe    = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
	hex64     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	tagRe     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}@sha256:[0-9a-f]{64}$`)
	urlRe     = regexp.MustCompile(`^https?://[A-Za-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._~+%-]+)+$`)
	binRe     = regexp.MustCompile(`^(\.|[a-z]+(/[a-z]+)*)$`)
)

var formats = map[string]bool{"tar.gz": true, "tar.xz": true, "zip": true, "source": true}

// checkURL refuses anything but a plain address; with from, one that isn't
// under it.
func checkURL(url, from string) error {
	if !urlRe.MatchString(url) || strings.Contains(url, "/..") || strings.Contains(url, "/./") ||
		strings.Contains(strings.ToLower(url), "%2e") || strings.Contains(strings.ToLower(url), "%2f") {
		return fmt.Errorf("%q isn't a plain download address", url)
	}
	if from != "" && !strings.HasPrefix(url, from) {
		return fmt.Errorf("%s isn't under its official address (%s)", url, from)
	}
	return nil
}

func (b PHPBuild) check(from string) error {
	switch {
	case !versionRe.MatchString(b.Version):
		return fmt.Errorf("bad version %q", b.Version)
	case !hex64.MatchString(b.SHA256):
		return errors.New("no SHA-256")
	case b.MinPHP != "" && !plainRe.MatchString(b.MinPHP):
		return fmt.Errorf("bad PHP version %q", b.MinPHP)
	case b.MinOwn != "" && !plainRe.MatchString(b.MinOwn):
		return fmt.Errorf("bad Project OWN version %q", b.MinOwn)
	}
	return checkURL(b.URL, from)
}

func (b DockerBuild) check(app string) error {
	switch {
	case !versionRe.MatchString(b.Version):
		return fmt.Errorf("bad version %q", b.Version)
	case b.MinOwn != "" && !plainRe.MatchString(b.MinOwn):
		return fmt.Errorf("bad Project OWN version %q", b.MinOwn)
	case len(b.Images) != len(dockerImages[app]):
		return fmt.Errorf("%d images, not the app's %d", len(b.Images), len(dockerImages[app]))
	}
	for _, name := range dockerImages[app] {
		if !tagRe.MatchString(b.Images[name]) {
			return fmt.Errorf("%s isn't pinned to a tag and digest", name)
		}
	}
	return nil
}

func (b RuntimeBuild) check(from string) error {
	switch {
	case !versionRe.MatchString(b.Version):
		return fmt.Errorf("bad version %q", b.Version)
	case !lineRe.MatchString(b.Line):
		return fmt.Errorf("bad line %q", b.Line)
	case b.Arch != "amd64" && b.Arch != "arm64":
		return fmt.Errorf("bad processor %q", b.Arch)
	case !hex64.MatchString(b.SHA256):
		return errors.New("no SHA-256")
	case !formats[b.Format] || b.Strip < 0 || b.Strip > 3 || !binRe.MatchString(b.Bin):
		return errors.New("bad format")
	case (b.Format == "source") != (b.Runtime == "ruby"):
		return errors.New("only Ruby is built from source")
	case b.MinOwn != "" && !plainRe.MatchString(b.MinOwn):
		return fmt.Errorf("bad Project OWN version %q", b.MinOwn)
	}
	return checkURL(b.URL, from)
}

// clean returns the list with only what this Project OWN can use, and says
// what it left out and why. A signed list's downloads must be official; the
// server owner's own list may use an address of theirs, such as a mirror in
// a closed network.
func (l *List) clean(official bool) (*List, []error) {
	out := &List{Made: l.Made, PHP: map[string][]PHPBuild{}, Docker: map[string][]DockerBuild{}, SafeFrom: map[string]string{}}
	var bad []error
	leave := func(app string, err error) { bad = append(bad, fmt.Errorf("%s: %w", app, err)) }
	for app, builds := range l.PHP {
		from, ok := phpFrom[app]
		if !ok {
			leave(app, errors.New("not a PHP app this Project OWN knows"))
			continue
		}
		if !official {
			from = ""
		}
		for _, b := range builds {
			if err := b.check(from); err != nil {
				leave(app, err)
				continue
			}
			out.PHP[app] = append(out.PHP[app], b)
		}
	}
	for app, builds := range l.Docker {
		if _, ok := dockerImages[app]; !ok {
			leave(app, errors.New("not a Docker app this Project OWN knows"))
			continue
		}
		for _, b := range builds {
			if err := b.check(app); err != nil {
				leave(app, err)
				continue
			}
			out.Docker[app] = append(out.Docker[app], b)
		}
	}
	for _, b := range l.Runtimes {
		from, ok := runtimeFrom[b.Runtime]
		if !ok {
			leave(b.Runtime, errors.New("not a language this Project OWN knows"))
			continue
		}
		if !official {
			from = ""
		}
		if err := b.check(from); err != nil {
			leave(b.Runtime+" "+b.Line, err)
			continue
		}
		out.Runtimes = append(out.Runtimes, b)
	}
	for app, v := range l.SafeFrom {
		if _, ok := phpFrom[app]; !ok || !versionRe.MatchString(v) {
			leave(app, errors.New("bad entry in safeFrom"))
			continue
		}
		out.SafeFrom[app] = v
	}
	return out, bad
}

// Check says everything that's wrong with a list that's about to be
// published: nothing in it may be left out by a server.
func (l *List) Check() error {
	_, bad := l.clean(true)
	if l.Made.IsZero() {
		bad = append(bad, errors.New("the list has no date"))
	}
	return errors.Join(bad...)
}

// Over is base with this list's versions in place of base's, for every app
// and language line it has any for. What only base has stays.
func (l *List) Over(base *List) *List {
	out := &List{Made: base.Made, PHP: map[string][]PHPBuild{}, Docker: map[string][]DockerBuild{}, SafeFrom: map[string]string{}}
	if l.Made.After(out.Made) {
		out.Made = l.Made
	}
	for _, from := range []*List{base, l} {
		for app, b := range from.PHP {
			if len(b) > 0 {
				out.PHP[app] = b
			}
		}
		for app, b := range from.Docker {
			if len(b) > 0 {
				out.Docker[app] = b
			}
		}
		for app, v := range from.SafeFrom {
			out.SafeFrom[app] = v
		}
	}
	type key struct{ runtime, line, arch string }
	has := map[key]bool{}
	for _, b := range l.Runtimes {
		has[key{b.Runtime, b.Line, b.Arch}] = true
	}
	out.Runtimes = append(out.Runtimes, l.Runtimes...)
	for _, b := range base.Runtimes {
		if !has[key{b.Runtime, b.Line, b.Arch}] {
			out.Runtimes = append(out.Runtimes, b)
		}
	}
	return out
}

// fits says whether this Project OWN is new enough for a build that needs
// min. A test build (its version has a dash) takes everything.
func fits(min string) bool {
	return min == "" || Program == "" || strings.Contains(Program, "-") || !Newer(Program, min)
}

// PHPBuild is the version of a one-click PHP app this server installs.
func (l *List) PHPBuild(app string) (PHPBuild, bool) {
	for _, b := range l.PHP[app] {
		if fits(b.MinOwn) {
			return b, true
		}
	}
	return PHPBuild{}, false
}

// DockerBuild is the version of a Docker app this server installs.
func (l *List) DockerBuild(app string) (DockerBuild, bool) {
	for _, b := range l.Docker[app] {
		if fits(b.MinOwn) {
			return b, true
		}
	}
	return DockerBuild{}, false
}

// DockerNext is the version an installed Docker app updates to, and whether
// it's newer than the one it has. It's the newest, except for an app that
// can't skip a major version.
func (l *List) DockerNext(app, have string) (DockerBuild, bool) {
	for _, b := range l.Docker[app] {
		if !fits(b.MinOwn) || (stepMajor[app] && major(b.Version) > major(have)+1) {
			continue
		}
		return b, Newer(have, b.Version)
	}
	return DockerBuild{}, false
}

// LanguageBuilds are the language versions this server can install.
func (l *List) LanguageBuilds() []RuntimeBuild {
	out := make([]RuntimeBuild, 0, len(l.Runtimes))
	seen := map[string]bool{}
	for _, b := range l.Runtimes {
		k := b.Runtime + " " + b.Line + " " + b.Arch
		if !seen[k] && fits(b.MinOwn) {
			seen[k] = true
			out = append(out, b)
		}
	}
	return out
}

// Unsafe says whether a version of an app has a security problem that a
// newer one fixed.
func (l *List) Unsafe(app, version string) bool {
	safe := l.SafeFrom[app]
	return safe != "" && version != "" && Newer(version, safe)
}

var numRe = regexp.MustCompile(`[0-9]+`)

func numbers(v string) []int {
	var out []int
	for _, n := range numRe.FindAllString(v, -1) {
		x, _ := strconv.Atoi(n)
		out = append(out, x)
	}
	return out
}

func major(v string) int {
	if n := numbers(v); len(n) > 0 {
		return n[0]
	}
	return 0
}

// Major is a version's first number.
func Major(v string) int { return major(v) }

// Newer says whether version b is newer than version a, number by number:
// 2.10 is newer than 2.9, and 12.4.1 than 12.4. What follows a plus, as in
// Java's 17.0.21+10, is a build of the same version, and only decides
// between those.
func Newer(a, b string) bool {
	va, ba, _ := strings.Cut(a, "+")
	vb, bb, _ := strings.Cut(b, "+")
	if d := compare(numbers(va), numbers(vb)); d != 0 || len(numbers(va)) == 0 {
		return d < 0 && len(numbers(va)) > 0
	}
	return compare(numbers(ba), numbers(bb)) < 0
}

func compare(x, y []int) int {
	for i := range min(len(x), len(y)) {
		if x[i] != y[i] {
			return x[i] - y[i]
		}
	}
	return len(x) - len(y)
}

// --- signing ---

// key.pem is the public half of the key lists are signed with; the private
// half is only in the repository's APP_LIST_SIGNING_KEY secret
// (tools/applist/key.sh makes the pair).
//
//go:embed key.pem
var keyPEM []byte

var publicKey = parseKey(keyPEM)

func parseKey(b []byte) ed25519.PublicKey {
	block, _ := pem.Decode(b)
	if block == nil {
		return nil
	}
	k, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil
	}
	pk, _ := k.(ed25519.PublicKey)
	return pk
}

// header starts what's signed, so nothing else signed with the key, ever,
// could pass for a list, and a list in a later format is told apart.
const header = "Project OWN app list 1\n"

// Seal writes a list as it's published: a line with the signature of
// everything after it, then the header and the list as JSON.
func Seal(l *List, key ed25519.PrivateKey) ([]byte, error) {
	if err := l.Check(); err != nil {
		return nil, err
	}
	j, err := json.MarshalIndent(l, "", " ")
	if err != nil {
		return nil, err
	}
	body := append([]byte(header), append(j, '\n')...)
	return append([]byte(b64(ed25519.Sign(key, body))+"\n"), body...), nil
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// Open checks a published list's signature and reads it.
func Open(raw []byte) (*List, error) { return open(raw, publicKey) }

func open(raw []byte, key ed25519.PublicKey) (*List, error) {
	if key == nil {
		return nil, errors.New("this Project OWN has no key to check app lists with")
	}
	line, body, ok := bytes.Cut(raw, []byte("\n"))
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(line)))
	if !ok || err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(key, body, sig) {
		return nil, errors.New("the app list's signature doesn't check out, so it wasn't used")
	}
	j, ok := bytes.CutPrefix(body, []byte(header))
	if !ok {
		return nil, errors.New("the app list is in a newer format: update Project OWN to read it")
	}
	var l List
	if err := json.Unmarshal(j, &l); err != nil {
		return nil, fmt.Errorf("the app list can't be read: %w", err)
	}
	if l.Made.IsZero() {
		return nil, errors.New("the app list has no date")
	}
	out, _ := l.clean(true)
	return out, nil
}

// --- the list in use ---

//go:embed builtin.json
var builtinJSON []byte

var builtin = func() *List {
	var l List
	if err := json.Unmarshal(builtinJSON, &l); err != nil {
		panic("the built-in app list: " + err.Error())
	}
	out, _ := l.clean(true)
	return out
}()

// Builtin is the list this Project OWN came with.
func Builtin() *List { return builtin }

// Where the list in use comes from.
const (
	FromProgram = "program" // the one built in
	FromSigned  = "signed"  // the signed one, newer than that
	FromOwner   = "own"     // with the server owner's own versions over it
)

var cur struct {
	sync.Mutex
	list  *List
	from  string
	stamp string
	fixed *List // tests' own
}

// Current is the list this server uses: the signed one if it's newer than
// the one built in, with the owner's own over it. It's read again when a
// file changes, so the panel and the helper, two programs, agree.
func Current() *List {
	l, _ := InUse()
	return l
}

// InUse is Current, and where it comes from.
func InUse() (*List, string) {
	cur.Lock()
	defer cur.Unlock()
	if cur.fixed != nil {
		return cur.fixed, FromOwner
	}
	if now := stamp(SignedFile) + stamp(OwnFile); cur.list == nil || now != cur.stamp {
		cur.list, cur.from = load()
		cur.stamp = now
	}
	return cur.list, cur.from
}

func stamp(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return "- "
	}
	return fmt.Sprintf("%d %d ", st.ModTime().UnixNano(), st.Size())
}

func load() (*List, string) {
	l, from := builtin, FromProgram
	if raw, err := os.ReadFile(SignedFile); err == nil && len(raw) <= MaxSize {
		if signed, err := Open(raw); err == nil && signed.Made.After(builtin.Made) {
			l, from = signed.Over(builtin), FromSigned
		}
	}
	if raw, err := os.ReadFile(OwnFile); err == nil && len(raw) <= MaxSize {
		var own List
		if json.Unmarshal(raw, &own) == nil {
			c, _ := own.clean(false)
			c.Made = time.Time{}
			l, from = c.Over(l), FromOwner
		}
	}
	return l, from
}

// OwnProblems says what's wrong with the owner's own list, if there is one.
func OwnProblems() []error {
	raw, err := os.ReadFile(OwnFile)
	if err != nil {
		return nil
	}
	var own List
	if err := json.Unmarshal(raw, &own); err != nil {
		return []error{fmt.Errorf("it isn't valid JSON: %w", err)}
	}
	_, bad := own.clean(false)
	return bad
}

// ErrNotNewer means a fetched list is no newer than the one in use.
var ErrNotNewer = errors.New("the app list isn't newer than the one in use")

// Take keeps a fetched list, once its signature checks out and if it's newer
// than the one in use. Only the helper, which is root, can write it.
func Take(raw []byte, now time.Time) (*List, error) {
	return take(raw, now, publicKey)
}

func take(raw []byte, now time.Time, key ed25519.PublicKey) (*List, error) {
	if len(raw) > MaxSize {
		return nil, errors.New("the app list is far bigger than it should be, so it wasn't used")
	}
	l, err := open(raw, key)
	if err != nil {
		return nil, err
	}
	if l.Made.After(now.Add(24 * time.Hour)) {
		return nil, fmt.Errorf("the app list is dated in the future (%s): is this server's clock right?", l.Made.Format("2 Jan 2006"))
	}
	have := builtin.Made
	if old, err := os.ReadFile(SignedFile); err == nil {
		if o, err := open(old, key); err == nil && o.Made.After(have) {
			have = o.Made
		}
	}
	if !l.Made.After(have) {
		return nil, ErrNotNewer
	}
	if err := os.MkdirAll(filepath.Dir(SignedFile), 0o755); err != nil {
		return nil, err
	}
	tmp := SignedFile + ".new"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return nil, err
	}
	os.Chmod(tmp, 0o644) // the panel reads it too, whatever root's umask is
	if err := os.Rename(tmp, SignedFile); err != nil {
		os.Remove(tmp)
		return nil, err
	}
	return l, nil
}

// Use puts a list in place of the server's until the function it returns is
// called: for tests.
func Use(l *List) func() {
	cur.Lock()
	defer cur.Unlock()
	was := cur.fixed
	cur.fixed = l
	return func() {
		cur.Lock()
		defer cur.Unlock()
		cur.fixed = was
	}
}

// UseKey checks lists with another key until the function it returns is
// called: for tests, which can't sign with the real one.
func UseKey(key ed25519.PublicKey) func() {
	was := publicKey
	publicKey = key
	return func() { publicKey = was }
}

// --- making a list ---

// AddPHP puts a tested version at the top of an app's, keeping the version
// before it for servers whose Project OWN is too old for this one.
func (l *List) AddPHP(app string, b PHPBuild) {
	if l.PHP == nil {
		l.PHP = map[string][]PHPBuild{}
	}
	l.PHP[app] = keep(b, l.PHP[app], func(x PHPBuild) (string, string) { return x.Version, x.MinOwn }, false)
}

// AddDocker does the same for a Docker app. One that can't skip a major
// version keeps the newest of each.
func (l *List) AddDocker(app string, b DockerBuild) {
	if l.Docker == nil {
		l.Docker = map[string][]DockerBuild{}
	}
	l.Docker[app] = keep(b, l.Docker[app], func(x DockerBuild) (string, string) { return x.Version, x.MinOwn }, stepMajor[app])
}

// AddRuntime does the same for a language line on one processor.
func (l *List) AddRuntime(b RuntimeBuild) {
	var same, rest []RuntimeBuild
	for _, x := range l.Runtimes {
		if x.Runtime == b.Runtime && x.Line == b.Line && x.Arch == b.Arch {
			same = append(same, x)
		} else {
			rest = append(rest, x)
		}
	}
	l.Runtimes = append(rest, keep(b, same, func(x RuntimeBuild) (string, string) { return x.Version, x.MinOwn }, false)...)
	sort.SliceStable(l.Runtimes, func(i, j int) bool {
		a, b := l.Runtimes[i], l.Runtimes[j]
		if a.Runtime != b.Runtime {
			return a.Runtime < b.Runtime
		}
		if a.Line != b.Line {
			return Newer(b.Line, a.Line)
		}
		return a.Arch < b.Arch
	})
}

// keepMajors is how many major versions a step-by-step app keeps.
const keepMajors = 4

// keep puts b first and, of the versions before it, only those someone still
// needs: one that works with an older Project OWN than everything newer
// does, and, for an app that goes through every major version, the newest of
// each.
func keep[T any](b T, old []T, of func(T) (version, minOwn string), majors bool) []T {
	version, lowest := of(b)
	out := []T{b}
	seen := map[int]bool{major(version): true}
	for _, x := range old {
		v, m := of(x)
		if !Newer(v, version) {
			continue // the same version, or a newer one that's being taken back
		}
		reaches := lowest != "" && (m == "" || Newer(m, lowest))
		step := majors && !seen[major(v)] && len(seen) < keepMajors
		if !reaches && !step {
			continue
		}
		out = append(out, x)
		seen[major(v)] = true
		if reaches {
			lowest = m
		}
	}
	return out
}
