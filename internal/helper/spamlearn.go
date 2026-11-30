package helper

// The spam filter learns. Rspamd's Bayes statistics live in a store of
// their own: Valkey (Redis where the system has no Valkey), run as Rspamd's
// user with no network at all, on a socket only that user can open, so
// nothing else on the server (sites' PHP included) can read or spoil what
// it has learned. It isn't the Valkey that apps use: that one, if
// installed, keeps running as it was.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/projectownhq/own/internal/mail"
	"github.com/projectownhq/own/internal/sysx"
)

const (
	storeUnit = "own-spam-store.service"
	storeConf = "/etc/own/spam-store.conf"
	storeData = "/var/lib/own-spam-store"
	// storeOwns marks that the spam filter installed the store's program
	// for itself: that package's own server-wide instance is kept off, and
	// it isn't the Valkey package until someone chooses that.
	storeOwns = "/etc/own/spam-store.installed"
)

// spamOwnsValkey says whether Valkey (or Redis) is here only for the spam
// filter: it installed it, and nobody has turned its own instance on since.
func spamOwnsValkey(ctx context.Context) bool {
	pkg, err := os.ReadFile(storeOwns)
	if err != nil {
		return false
	}
	for _, b := range storeBinaries {
		if b.pkg == strings.TrimSpace(string(pkg)) {
			r, _ := sysx.Run(ctx, 30*time.Second, nil, "systemctl", "is-enabled", b.service)
			return strings.TrimSpace(r.Output) != "enabled"
		}
	}
	return false
}

// storeBinaries are the store programs, in the order they're preferred,
// with their Debian package and that package's own server-wide service.
var storeBinaries = []struct{ bin, pkg, service string }{
	{"/usr/bin/valkey-server", "valkey-server", "valkey-server.service"},
	{"/usr/bin/redis-server", "redis-server", "redis-server.service"},
}

func storeBinary() string {
	for _, b := range storeBinaries {
		if fileExists(b.bin) {
			return b.bin
		}
	}
	return ""
}

func storeConfText() string {
	return `# Written by Project OWN. Don't edit: the panel rewrites this file.
# The spam filter's learning: no port, a socket only Rspamd's user can open.
port 0
unixsocket ` + mail.StoreSocket + `
unixsocketperm 700
dir ` + storeData + `
dbfilename bayes.rdb
save 900 1
save 300 10
appendonly no
maxmemory 128mb
maxmemory-policy volatile-ttl
daemonize no
logfile ""
`
}

func storeUnitText(bin string) string {
	return `# Written by Project OWN. Don't edit: the panel rewrites this file.
[Unit]
Description=Project OWN: what the spam filter has learned (its own store, no network)
Before=rspamd.service

[Service]
Type=simple
User=` + mail.RspamdUser + `
Group=` + mail.RspamdUser + `
ExecStart=` + bin + ` ` + storeConf + `
RuntimeDirectory=own-spam-store
RuntimeDirectoryMode=0700
StateDirectory=own-spam-store
StateDirectoryMode=0700
UMask=0077
Restart=on-failure
RestartSec=3
MemoryMax=300M
NoNewPrivileges=yes
PrivateNetwork=yes
RestrictAddressFamilies=AF_UNIX
PrivateTmp=yes
PrivateDevices=yes
ProtectSystem=strict
ProtectHome=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
RestrictSUIDSGID=yes
RestrictNamespaces=yes
RestrictRealtime=yes
LockPersonality=yes
CapabilityBoundingSet=

[Install]
WantedBy=multi-user.target
`
}

// ensureSpamStore sets up the store and starts it. When it installs the
// store's program, that package's own server-wide instance (which its
// install starts) is stopped and turned off; turned off, not masked, as the
// package unmasks itself, and its updates don't start a service that's off.
func ensureSpamStore(ctx context.Context, log *logBuf) error {
	if storeBinary() == "" {
		pkg, svc := storeBinaries[1].pkg, storeBinaries[1].service
		if aptAvailable(ctx, storeBinaries[0].pkg) {
			pkg, svc = storeBinaries[0].pkg, storeBinaries[0].service
		}
		log.Printf("Installing %s for the spam filter to learn with: its own, on a socket only the spam filter can open", pkg)
		args := []string{"install", "-y", "-q", "--no-install-recommends", "-o", "Dpkg::Options::=--force-confold", pkg}
		if _, err := aptGet(ctx, 10*time.Minute, log, args...); err != nil {
			aptUpdate(ctx, log)
			if r, err := aptGet(ctx, 10*time.Minute, log, args...); err != nil {
				return fmt.Errorf("couldn't install %s: %s", pkg, sysx.Tail(r.Output, 3))
			}
		}
		writeFileAtomic(storeOwns, []byte(pkg+"\n"), 0o644)
		sysx.Run(ctx, time.Minute, nil, "systemctl", "disable", "--now", svc)
	}
	bin := storeBinary()
	if bin == "" {
		return errors.New("the spam filter's store didn't install")
	}
	g, err := user.LookupGroup(mail.RspamdUser)
	if err != nil {
		return fmt.Errorf("Rspamd's user is missing: %w", err)
	}
	gid, _ := strconv.Atoi(g.Gid)
	changed := false
	for _, f := range []struct {
		path, text string
		mode       os.FileMode
	}{{storeConf, storeConfText(), 0o640}, {unitDir + "/" + storeUnit, storeUnitText(bin), 0o644}} {
		if b, err := os.ReadFile(f.path); err == nil && string(b) == f.text {
			continue
		}
		if err := writeFileAtomic(f.path, []byte(f.text), f.mode); err != nil {
			return err
		}
		changed = true
	}
	os.Chown(storeConf, 0, gid)
	if changed {
		sysx.Run(ctx, time.Minute, nil, "systemctl", "daemon-reload")
		sysx.Run(ctx, time.Minute, nil, "systemctl", "enable", storeUnit)
		if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "restart", storeUnit); err != nil {
			return fmt.Errorf("the spam filter's store didn't start: %s", sysx.Tail(r.Output, 3))
		}
	} else if r, err := sysx.Run(ctx, time.Minute, nil, "systemctl", "enable", "--now", storeUnit); err != nil {
		return fmt.Errorf("the spam filter's store didn't start: %s", sysx.Tail(r.Output, 3))
	}
	for i := 0; i < 20 && !fileExists(mail.StoreSocket); i++ {
		time.Sleep(500 * time.Millisecond)
	}
	if !fileExists(mail.StoreSocket) {
		return errors.New("the spam filter's store started, but its socket didn't appear")
	}
	return nil
}

// removeSpamStore stops the store and deletes what it learned. Its program
// goes too, if only the spam filter used it.
func removeSpamStore(ctx context.Context, log *logBuf) {
	sysx.Run(ctx, time.Minute, nil, "systemctl", "disable", "--now", storeUnit)
	os.Remove(unitDir + "/" + storeUnit)
	os.Remove(storeConf)
	os.RemoveAll(storeData)
	os.RemoveAll(mail.LearnDir)
	os.Remove(mail.RspamdOverride + "/worker-controller.inc")
	sysx.Run(ctx, time.Minute, nil, "systemctl", "daemon-reload")
	if spamOwnsValkey(ctx) {
		pkg, _ := os.ReadFile(storeOwns)
		name := strings.TrimSpace(string(pkg))
		log.Printf("Removing %s: only the spam filter used it", name)
		aptGet(ctx, 10*time.Minute, log, "remove", "-y", "-q", name)
	}
	os.Remove(storeOwns)
}

// SpamLearned is how much the spam filter has learned.
type SpamLearned struct {
	Spam   int `json:"spam"`
	Ham    int `json:"ham"`
	Needed int `json:"needed"` // of each, before it uses what it learned
}

var learnedRe = regexp.MustCompile(`Statfile: (BAYES_SPAM|BAYES_HAM)\b.*?learned: (\d+)`)

func spamLearned(ctx context.Context) (SpamLearned, error) {
	out := SpamLearned{Needed: 200}
	if !haveSpam() || !fileExists(mail.ControllerSock) {
		return out, errors.New("the spam filter isn't learning yet")
	}
	r, err := sysx.Run(ctx, 30*time.Second, nil, "rspamc", "-h", mail.ControllerSock, "stat")
	if err != nil {
		return out, fmt.Errorf("the spam filter didn't answer: %s", sysx.Tail(r.Output, 2))
	}
	for _, m := range learnedRe.FindAllStringSubmatch(r.Output, -1) {
		n, _ := strconv.Atoi(m[2])
		if m[1] == "BAYES_SPAM" {
			out.Spam = n
		} else {
			out.Ham = n
		}
	}
	return out, nil
}

func init() {
	register("spam.learned", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		return spamLearned(ctx)
	})
}
