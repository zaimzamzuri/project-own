package applist

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sum = "8974c283700efacd0f8ee5eafcc66d7a1297515ab04fbfe978b25e30f8770257"

func wp(v, minOwn string) PHPBuild {
	return PHPBuild{Version: v, URL: "https://wordpress.org/wordpress-" + v + ".tar.gz", SHA256: sum, MinPHP: "7.4", MinOwn: minOwn}
}

func n8n(v string) DockerBuild {
	return DockerBuild{Version: v, Images: map[string]string{"docker.io/n8nio/n8n": v + "@sha256:" + sum}}
}

func cloud(v string) DockerBuild {
	return DockerBuild{Version: v, Images: map[string]string{"docker.io/library/nextcloud": v + "-apache@sha256:" + sum}}
}

// here points the server's files at a folder of the test's own.
func here(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	s, o := SignedFile, OwnFile
	SignedFile, OwnFile = filepath.Join(dir, "app-list.txt"), filepath.Join(dir, "app-list.json")
	t.Cleanup(func() { SignedFile, OwnFile = s, o })
}

func TestBuiltin(t *testing.T) {
	var raw List
	if err := json.Unmarshal(builtinJSON, &raw); err != nil {
		t.Fatal(err)
	}
	if err := raw.Check(); err != nil {
		t.Errorf("the built-in list has entries a server would refuse: %v", err)
	}
	for app := range phpFrom {
		if _, ok := builtin.PHPBuild(app); !ok {
			t.Errorf("no %s", app)
		}
	}
	for app := range dockerImages {
		if _, ok := builtin.DockerBuild(app); !ok {
			t.Errorf("no %s", app)
		}
	}
	for lang := range runtimeFrom {
		arches := map[string]bool{}
		for _, b := range builtin.LanguageBuilds() {
			if b.Runtime == lang {
				arches[b.Arch] = true
			}
		}
		if !arches["amd64"] || !arches["arm64"] {
			t.Errorf("%s isn't there for both processors: %v", lang, arches)
		}
	}
	if publicKey == nil {
		t.Error("key.pem has no Ed25519 public key")
	}
}

func TestSealAndOpen(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	l := &List{Made: time.Now().UTC().Truncate(time.Second), PHP: map[string][]PHPBuild{"wordpress": {wp("9.9", "")}}}
	raw, err := Seal(l, priv)
	if err != nil {
		t.Fatal(err)
	}
	got, err := open(raw, pub)
	if err != nil || got.PHP["wordpress"][0].Version != "9.9" || !got.Made.Equal(l.Made) {
		t.Fatalf("%+v %v", got, err)
	}
	for name, bad := range map[string][]byte{
		"changed":      []byte(strings.Replace(string(raw), "9.9", "9.8", 1)),
		"longer":       append(append([]byte{}, raw...), ' '),
		"no signature": raw[strings.IndexByte(string(raw), '\n')+1:],
		"empty":        nil,
		"a page":       []byte("<html>Not found</html>"),
	} {
		if _, err := open(bad, pub); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := open(raw, other); err == nil {
		t.Error("a list signed with another key was accepted")
	}
	if _, err := Open(raw); err == nil {
		t.Error("a list signed with a key that isn't Project OWN's was accepted")
	}
	// something else signed with the right key isn't a list
	j, _ := json.Marshal(l)
	if _, err := open(sealed(priv, append([]byte("Project OWN app list 2\n"), j...)), pub); err == nil || !strings.Contains(err.Error(), "newer format") {
		t.Errorf("another format: %v", err)
	}
	// what no server would use can't be signed in the first place
	l.PHP["wordpress"][0].URL = "https://example.com/wordpress-9.9.tar.gz"
	if _, err := Seal(l, priv); err == nil {
		t.Error("signed a download that isn't official")
	}
}

func sealed(priv ed25519.PrivateKey, body []byte) []byte {
	return append([]byte(b64(ed25519.Sign(priv, body))+"\n"), body...)
}

func TestOnlyOfficial(t *testing.T) {
	bad := &List{
		PHP: map[string][]PHPBuild{
			"wordpress": {
				{Version: "9.9", URL: "https://example.com/wordpress-9.9.tar.gz", SHA256: sum},
				{Version: "9.9", URL: "http://wordpress.org/wordpress-9.9.tar.gz", SHA256: sum},
				{Version: "9.9", URL: "https://wordpress.org.example.com/wordpress-9.9.tar.gz", SHA256: sum},
				{Version: "9.9", URL: "https://wordpress.org/../evil", SHA256: sum},
				{Version: "9.9", URL: "https://wordpress.org/wordpress-9.9.tar.gz?to=evil", SHA256: sum},
				{Version: "9.9", URL: "https://wordpress.org/wordpress-9.9.tar.gz", SHA256: "abc"},
				{Version: "9.9; rm -rf /", URL: "https://wordpress.org/wordpress-9.9.tar.gz", SHA256: sum},
				wp("9.8", ""),
			},
			"joomla":   {{Version: "9.9", URL: "https://github.com/joomla/joomla-cms/releases/download/%2e%2e/%2e%2e/x.tar.gz", SHA256: sum}},
			"backdoor": {{Version: "1.0", URL: "https://wordpress.org/x.tar.gz", SHA256: sum}},
		},
		Docker: map[string][]DockerBuild{
			"n8n": {
				{Version: "9.9.9", Images: map[string]string{"docker.io/evil/n8n": "9.9.9@sha256:" + sum}},
				{Version: "9.9.9", Images: map[string]string{"docker.io/n8nio/n8n": "9.9.9"}},
				{Version: "9.9.9", Images: map[string]string{"docker.io/n8nio/n8n": "9.9.9@sha256:" + sum + "\n    privileged: true"}},
				{Version: "9.9.9", Images: map[string]string{"docker.io/n8nio/n8n": "9.9.9@sha256:" + sum, "docker.io/evil/x": "1@sha256:" + sum}},
				n8n("9.9.8"),
			},
			"mystery": {n8n("1.0.0")},
		},
		Runtimes: []RuntimeBuild{
			{Runtime: "node", Line: "22", Version: "22.99.0", Arch: "amd64", URL: "https://nodejs.org/dist/v22.99.0/x.tar.xz", SHA256: sum, Format: "tar.xz", Strip: 1, Bin: "../../bin"},
			{Runtime: "node", Line: "22", Version: "22.99.0", Arch: "amd64", URL: "https://nodejs.org/dist/v22.99.0/x.tar.xz", SHA256: sum, Format: "source", Strip: 1, Bin: "bin"},
			{Runtime: "node", Line: "../22", Version: "22.99.0", Arch: "amd64", URL: "https://nodejs.org/dist/v22.99.0/x.tar.xz", SHA256: sum, Format: "tar.xz", Strip: 1, Bin: "bin"},
			{Runtime: "cobol", Line: "1", Version: "1.0", Arch: "amd64", URL: "https://nodejs.org/x.zip", SHA256: sum, Format: "zip", Bin: "."},
			{Runtime: "node", Line: "22", Version: "22.98.0", Arch: "amd64", URL: "https://nodejs.org/dist/v22.98.0/x.tar.xz", SHA256: sum, Format: "tar.xz", Strip: 1, Bin: "bin"},
		},
	}
	got, problems := bad.clean(true)
	if len(got.PHP) != 1 || len(got.PHP["wordpress"]) != 1 || got.PHP["wordpress"][0].Version != "9.8" {
		t.Errorf("PHP: %+v", got.PHP)
	}
	if len(got.Docker) != 1 || len(got.Docker["n8n"]) != 1 || got.Docker["n8n"][0].Version != "9.9.8" {
		t.Errorf("Docker: %+v", got.Docker)
	}
	if len(got.Runtimes) != 1 || got.Runtimes[0].Version != "22.98.0" {
		t.Errorf("languages: %+v", got.Runtimes)
	}
	if len(problems) != 18 {
		t.Errorf("%d problems, not 18: %v", len(problems), problems)
	}
	// the server owner's own list may name a mirror of theirs, with a checksum
	own, _ := (&List{PHP: map[string][]PHPBuild{"wordpress": {{Version: "9.9", URL: "http://mirror.lan:8080/wordpress-9.9.tar.gz", SHA256: sum}, {Version: "9.9", URL: "http://mirror.lan/x.tar.gz"}}}}).clean(false)
	if len(own.PHP["wordpress"]) != 1 {
		t.Errorf("own: %+v", own.PHP)
	}
}

func TestTake(t *testing.T) {
	here(t)
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	now := builtin.Made.Add(30 * 24 * time.Hour)
	seal := func(made time.Time, v string) []byte {
		raw, err := Seal(&List{Made: made, PHP: map[string][]PHPBuild{"wordpress": {wp(v, "")}}}, priv)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if _, err := take(seal(builtin.Made.Add(-time.Hour), "9.1"), now, pub); !errors.Is(err, ErrNotNewer) {
		t.Errorf("a list older than the one built in: %v", err)
	}
	newer := seal(builtin.Made.Add(48*time.Hour), "9.3")
	if _, err := take(newer, now, pub); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(SignedFile); err != nil || st.Size() != int64(len(newer)) {
		t.Errorf("it wasn't kept: %v", err)
	}
	if _, err := take(newer, now, pub); !errors.Is(err, ErrNotNewer) {
		t.Errorf("the same list again: %v", err)
	}
	if _, err := take(seal(builtin.Made.Add(24*time.Hour), "9.2"), now, pub); !errors.Is(err, ErrNotNewer) {
		t.Errorf("an older list played back: %v", err)
	}
	if _, err := take(seal(now.Add(72*time.Hour), "9.4"), now, pub); err == nil || errors.Is(err, ErrNotNewer) {
		t.Errorf("a list from the future: %v", err)
	}
	if b, _ := os.ReadFile(SignedFile); string(b) != string(newer) {
		t.Error("a refused list replaced the good one")
	}
	if _, err := take(make([]byte, MaxSize+1), now, pub); err == nil {
		t.Error("a huge file was taken")
	}
}

// TestInUse goes through what a server's folder can hold.
func TestInUse(t *testing.T) {
	here(t)
	l, from := InUse()
	if from != FromProgram || l != builtin {
		t.Fatalf("from %s", from)
	}
	// a file that isn't signed with Project OWN's key is ignored
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	raw, _ := Seal(&List{Made: builtin.Made.Add(time.Hour), PHP: map[string][]PHPBuild{"wordpress": {wp("9.9", "")}}}, priv)
	os.WriteFile(SignedFile, raw, 0o644)
	if l, from = InUse(); from != FromProgram {
		t.Errorf("a forged list is in use, from %s", from)
	}
	// the owner's own goes over it, for the apps it names
	os.WriteFile(OwnFile, []byte(`{"docker":{"n8n":[{"version":"9.9.9","images":{"docker.io/n8nio/n8n":"9.9.9@sha256:`+sum+`"}}]},"php":{"wordpress":[{"version":"x"}]}}`), 0o644)
	l, from = InUse()
	if b, _ := l.DockerBuild("n8n"); from != FromOwner || b.Version != "9.9.9" {
		t.Errorf("own: %s %+v", from, b)
	}
	if b, _ := l.PHPBuild("wordpress"); b.Version != builtin.PHP["wordpress"][0].Version {
		t.Errorf("a broken entry replaced a good one: %+v", b)
	}
	if !l.Made.Equal(builtin.Made) {
		t.Errorf("made %s", l.Made)
	}
	if p := OwnProblems(); len(p) != 1 || !strings.Contains(p[0].Error(), "wordpress") {
		t.Errorf("problems: %v", p)
	}
	// and goes when the file does
	os.Remove(OwnFile)
	if _, from = InUse(); from != FromProgram {
		t.Errorf("from %s", from)
	}
	if OwnProblems() != nil {
		t.Error("problems with no file")
	}
}

func TestWhichVersion(t *testing.T) {
	defer func(p string) { Program = p }(Program)
	l := &List{PHP: map[string][]PHPBuild{"wordpress": {wp("9.0", "0.40.0"), wp("8.0", "0.35.0"), wp("7.0", "")}},
		Docker: map[string][]DockerBuild{"n8n": {n8n("4.1.0")}, "nextcloud": {cloud("37.0.1"), cloud("36.0.4"), cloud("35.0.9")}}}
	for own, want := range map[string]string{"0.32.0": "7.0", "0.35.0": "8.0", "0.39.9": "8.0", "0.40.0": "9.0", "0.41.0": "9.0", "0.32.0-test": "9.0", "": "9.0"} {
		Program = own
		if b, ok := l.PHPBuild("wordpress"); !ok || b.Version != want {
			t.Errorf("Project OWN %s: WordPress %s, not %s", own, b.Version, want)
		}
	}
	for have, want := range map[string]string{"3.4.1": "4.1.0 true", "4.1.0": "4.1.0 false", "4.2.0": "4.1.0 false"} {
		b, newer := l.DockerNext("n8n", have)
		if got := b.Version + map[bool]string{true: " true", false: " false"}[newer]; got != want {
			t.Errorf("n8n from %s: %s, not %s", have, got, want)
		}
	}
	// Nextcloud goes through every major version
	for have, want := range map[string]string{"34.0.2": "35.0.9 true", "35.0.3": "36.0.4 true", "36.0.4": "37.0.1 true", "37.0.1": "37.0.1 false"} {
		b, newer := l.DockerNext("nextcloud", have)
		if got := b.Version + map[bool]string{true: " true", false: " false"}[newer]; got != want {
			t.Errorf("Nextcloud from %s: %s, not %s", have, got, want)
		}
	}
	if b, newer := l.DockerNext("nextcloud", "33.0.1"); newer {
		t.Errorf("Nextcloud 33 can't get to %s in one step", b.Version)
	}
	if _, newer := l.DockerNext("gone", "1.0"); newer {
		t.Error("an app the list doesn't have")
	}
}

func TestAdd(t *testing.T) {
	versions := func(bs []PHPBuild) string {
		var v []string
		for _, b := range bs {
			v = append(v, b.Version+"/"+b.MinOwn)
		}
		return strings.Join(v, " ")
	}
	l := &List{}
	l.AddPHP("wordpress", wp("7.0", ""))
	l.AddPHP("wordpress", wp("7.1", ""))
	if got := versions(l.PHP["wordpress"]); got != "7.1/" {
		t.Error(got)
	}
	l.AddPHP("wordpress", wp("8.0", "0.35.0")) // older servers keep 7.1
	l.AddPHP("wordpress", wp("8.1", "0.35.0"))
	if got := versions(l.PHP["wordpress"]); got != "8.1/0.35.0 7.1/" {
		t.Error(got)
	}
	l.AddPHP("wordpress", wp("9.0", "0.40.0"))
	if got := versions(l.PHP["wordpress"]); got != "9.0/0.40.0 8.1/0.35.0 7.1/" {
		t.Error(got)
	}
	l.AddPHP("wordpress", wp("8.2", "")) // 9.0 is taken back
	if got := versions(l.PHP["wordpress"]); got != "8.2/" {
		t.Error(got)
	}
	for _, v := range []string{"33.0.1", "34.0.0", "34.0.5", "35.0.1", "36.0.0", "37.0.0", "37.0.2"} {
		l.AddDocker("nextcloud", cloud(v))
	}
	var got []string
	for _, b := range l.Docker["nextcloud"] {
		got = append(got, b.Version)
	}
	if strings.Join(got, " ") != "37.0.2 36.0.0 35.0.1 34.0.5" {
		t.Error(got)
	}
	l.AddDocker("n8n", n8n("3.0.0"))
	l.AddDocker("n8n", n8n("4.0.0"))
	if len(l.Docker["n8n"]) != 1 {
		t.Errorf("%+v", l.Docker["n8n"])
	}
	for _, b := range builtin.Runtimes {
		l.AddRuntime(b)
	}
	if len(l.Runtimes) != len(builtin.Runtimes) {
		t.Errorf("%d languages, not %d", len(l.Runtimes), len(builtin.Runtimes))
	}
	b := builtin.Runtimes[0]
	b.Version = "99.0.0"
	l.AddRuntime(b)
	if len(l.Runtimes) != len(builtin.Runtimes) {
		t.Error("the version before a new one was kept")
	}
}

func TestOver(t *testing.T) {
	base := &List{Made: time.Unix(1000, 0), PHP: map[string][]PHPBuild{"wordpress": {wp("7.0", "")}, "matomo": {{Version: "6"}}},
		Runtimes: []RuntimeBuild{{Runtime: "node", Line: "20", Arch: "amd64", Version: "20.1"}, {Runtime: "node", Line: "22", Arch: "amd64", Version: "22.1"}}}
	l := (&List{Made: time.Unix(2000, 0), PHP: map[string][]PHPBuild{"wordpress": {wp("7.1", "")}},
		Runtimes: []RuntimeBuild{{Runtime: "node", Line: "22", Arch: "amd64", Version: "22.2"}, {Runtime: "node", Line: "24", Arch: "amd64", Version: "24.1"}}}).Over(base)
	if l.PHP["wordpress"][0].Version != "7.1" || len(l.PHP["matomo"]) != 1 || l.Made.Unix() != 2000 {
		t.Errorf("%+v", l)
	}
	got := map[string]bool{}
	for _, b := range l.LanguageBuilds() {
		got[b.Version] = true
	}
	if len(got) != 3 || !got["20.1"] || !got["22.2"] || !got["24.1"] { // a line the new list drops stays
		t.Errorf("%v", got)
	}
}

func TestNewer(t *testing.T) {
	for _, c := range [][2]string{{"2.9.9", "2.10.0"}, {"12.4", "12.4.1"}, {"0.8.1", "0.12.0"}, {"2026.11.1", "2026.12.0"}, {"17.0.21+10", "17.0.21.1+2"}, {"21.0.12+8-LTS", "21.0.13.1+2-LTS"}} {
		if !Newer(c[0], c[1]) || Newer(c[1], c[0]) || Newer(c[0], c[0]) {
			t.Errorf("%v", c)
		}
	}
	if Newer("", "1.0") {
		t.Error("an unknown version isn't older than anything")
	}
	l := &List{SafeFrom: map[string]string{"venturi": "0.11.3"}}
	if !l.Unsafe("venturi", "0.8.1") || l.Unsafe("venturi", "0.11.3") || l.Unsafe("venturi", "0.12.0") || l.Unsafe("venturi", "") || l.Unsafe("matomo", "1.0") {
		t.Error("which versions aren't safe")
	}
}
