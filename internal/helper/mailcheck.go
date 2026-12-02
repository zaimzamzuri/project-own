package helper

// The email checker: can this server send email that arrives? It runs only
// when someone asks, and contacts: OpenDNS (to learn the public IP), Gmail's
// mail server (to see if port 25 is open), and the Spamhaus, SpamCop and
// Barracuda blocklists over DNS.

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"
)

// MailCheck is one finding of the email checker.
type MailCheck struct {
	ID     string `json:"id"`
	Level  string `json:"level"` // ok, warn, bad
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Fix    string `json:"fix,omitempty"`
}

func init() {
	register("mail.check", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		return checkMail(ctx), nil
	})
	register("net.publicip", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		ip, err := publicIP(ctx)
		if err != nil {
			return nil, err
		}
		return ip.String(), nil
	})
}

// publicIP asks OpenDNS's resolver for myip.opendns.com, which answers with
// the address the question came from.
func publicIP(ctx context.Context) (net.IP, error) {
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		d := net.Dialer{Timeout: 5 * time.Second}
		return d.DialContext(ctx, "udp", "208.67.222.222:53")
	}}
	ips, err := r.LookupIP(ctx, "ip4", "myip.opendns.com")
	if err != nil || len(ips) == 0 {
		return nil, fmt.Errorf("couldn't find this server's public address: %v", err)
	}
	return ips[0], nil
}

func checkMail(ctx context.Context) []MailCheck {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var out []MailCheck
	ip, err := publicIP(ctx)
	if err != nil {
		return []MailCheck{{ID: "ip", Level: "warn", Title: "Couldn't find this server's public address", Detail: err.Error()}}
	}
	out = append(out, MailCheck{ID: "ip", Level: "ok", Title: "Public address", Detail: ip.String()})
	out = append(out, checkPort25(ctx))
	out = append(out, checkPTR(ctx, ip))
	out = append(out, checkBlocklists(ctx, ip)...)
	return out
}

// checkPort25 tries to say hello to Gmail's mail server.
func checkPort25(ctx context.Context) MailCheck {
	c := MailCheck{ID: "port25"}
	mx, err := net.DefaultResolver.LookupMX(ctx, "gmail.com")
	if err != nil || len(mx) == 0 {
		c.Level, c.Title, c.Detail = "warn", "Couldn't look up Gmail's mail server", fmt.Sprint(err)
		return c
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(strings.TrimSuffix(mx[0].Host, "."), "25"))
	if err != nil {
		c.Level, c.Title = "bad", "Outgoing email is blocked (port 25)"
		c.Detail = "This server can't reach other mail servers, so email it sends directly won't arrive."
		c.Fix = "Many cloud providers block port 25: Google Cloud always, Oracle Cloud by default (it can be lifted on request), AWS and DigitalOcean on new accounts. Ask your provider to unblock it, or send through an email service (SMTP relay) such as Brevo, Mailgun, Amazon SES or your mailbox provider."
		return c
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	line, _ := bufio.NewReader(conn).ReadString('\n')
	if !strings.HasPrefix(line, "220") {
		c.Level, c.Title, c.Detail = "warn", "Port 25 is open, but the mail server didn't greet normally", strings.TrimSpace(line)
		return c
	}
	conn.Write([]byte("QUIT\r\n"))
	c.Level, c.Title, c.Detail = "ok", "Outgoing email isn't blocked (port 25 is open)", "Gmail's mail server answered."
	return c
}

// checkPTR looks for a reverse DNS name that points back to the same address.
func checkPTR(ctx context.Context, ip net.IP) MailCheck {
	c := MailCheck{ID: "ptr"}
	names, err := net.DefaultResolver.LookupAddr(ctx, ip.String())
	if err != nil || len(names) == 0 {
		c.Level, c.Title = "warn", "No reverse DNS name for "+ip.String()
		c.Detail = "Mail servers trust email more when the sending address has a name that points back to it."
		c.Fix = "Set the reverse DNS (PTR) record to a name such as mail.yourdomain.com in your provider's control panel, and point that name's A record at " + ip.String() + "."
		return c
	}
	name := strings.TrimSuffix(names[0], ".")
	addrs, _ := net.DefaultResolver.LookupHost(ctx, name)
	for _, a := range addrs {
		if a == ip.String() {
			c.Level, c.Title, c.Detail = "ok", "Reverse DNS matches", ip.String()+" is "+name+", which points back to it."
			return c
		}
	}
	c.Level, c.Title = "warn", "Reverse DNS doesn't point back"
	c.Detail = ip.String() + " says it's " + name + ", but " + name + " doesn't point to " + ip.String() + "."
	c.Fix = "Point " + name + "'s A record at " + ip.String() + ", or change the reverse DNS name to one that does."
	return c
}

var blocklists = []struct{ zone, name string }{
	{"zen.spamhaus.org", "Spamhaus"},
	{"bl.spamcop.net", "SpamCop"},
	{"b.barracudacentral.org", "Barracuda"},
}

// checkBlocklists asks DNS blocklists whether the address is listed.
func checkBlocklists(ctx context.Context, ip net.IP) []MailCheck {
	v4 := ip.To4()
	if v4 == nil {
		return nil
	}
	rev := fmt.Sprintf("%d.%d.%d.%d", v4[3], v4[2], v4[1], v4[0])
	var out []MailCheck
	for _, bl := range blocklists {
		c := MailCheck{ID: "bl-" + bl.name}
		addrs, err := net.DefaultResolver.LookupHost(ctx, rev+"."+bl.zone)
		switch {
		case err != nil: // NXDOMAIN: not listed
			c.Level, c.Title = "ok", "Not on the "+bl.name+" blocklist"
		case len(addrs) > 0 && strings.HasPrefix(addrs[0], "127.255.255."):
			c.Level, c.Title = "warn", "Couldn't check the "+bl.name+" blocklist"
			c.Detail = "It refuses questions that come through big public DNS servers, which this server uses."
		default:
			c.Level, c.Title = "bad", "Listed on the "+bl.name+" blocklist"
			c.Detail = "Many mail servers reject email from addresses on this list."
			c.Fix = "Look up " + ip.String() + " on " + bl.name + "'s website to see why and how to be removed. A server's address is often listed because of its previous user."
		}
		out = append(out, c)
	}
	return out
}
