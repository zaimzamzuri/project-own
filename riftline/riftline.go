// Package riftline holds the Riftline relay, which Project OWN runs as a
// one-click app.
//
// Riftline (https://github.com/zaimzamzuri/riftline) is a Windows app that
// sends a game's traffic through a relay you run, on a better path than
// your internet provider's: closer to the game's servers, or around a
// congested route. The relay is a small UDP program (relay.py, standard
// library Python, MIT, kept the same as Riftline's own copy): it carries
// each session's packets to one game server and back, only for apps that
// know its key, and never to private addresses or ports below 1024.
//
// Players add a relay to Riftline by pasting its code, which holds the
// relay's address, port and key: rift1:HOST:PORT:KEY.
package riftline

import (
	_ "embed"
	"fmt"
	"regexp"
	"strconv"
)

// Relay is the relay program, relay.py.
//
//go:embed relay.py
var Relay string

// Port is the relay's usual UDP port.
const Port = 29870

var (
	hostRe = regexp.MustCompile(`^[A-Za-z0-9.-]{1,253}$`)
	keyRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
)

// Code is what players paste into Riftline to add a relay. Riftline reads
// exactly this form, so the host must be a name or an IPv4 address.
func Code(host string, port int, key string) (string, error) {
	if !hostRe.MatchString(host) {
		return "", fmt.Errorf("the relay code needs this server's name or IPv4 address, not %q: open the panel by that address to see it", host)
	}
	if port < 1 || port > 65535 || !keyRe.MatchString(key) {
		return "", fmt.Errorf("the relay's port or key isn't valid")
	}
	return "rift1:" + host + ":" + strconv.Itoa(port) + ":" + key, nil
}
