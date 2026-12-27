// Package safehttp reaches addresses that somebody typed into the web app, such as that of
// an identity provider. Only what is on the public internet can be reached, unless whoever
// runs the server allows more.
package safehttp

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"

	"platrium/pkg/ipranges"
)

// Config says what else can be reached.
type Config struct {
	PrivateNetworks []string `env:"OUTBOUND_PRIVATE_NETWORKS" help:"Private addresses that administrators may enter for identity providers, WorkSpace apps and the like, such as 10.0.0.0/8,192.168.1.5. Without it, only public addresses can be reached. All administrators of all organizations can then make this server connect to them."`
}

const setting = "OUTBOUND_PRIVATE_NETWORKS"

// Check returns what is wrong with the settings.
func (c Config) Check() []string {
	_, problems := ipranges.Parse(setting, c.PrivateNetworks)
	return problems
}

// ErrPrivate means that an address isn't on the public internet, and nobody allowed it.
var ErrPrivate = errors.New("it is a private address, which " + setting + " doesn't allow")

const (
	dialTimeout  = 10 * time.Second
	maxRedirects = 3
)

// Client returns a client whose requests take so long at most. It checks the IP address
// that it is about to connect to, so it doesn't matter what a name resolves to or where a
// redirect leads. For the same reason it uses no proxy.
//
// Whoever typed the address must not see what is wrong with it in detail, or they could
// find out what there is in the network of the server.
func (c Config) Client(timeout time.Duration) *http.Client {
	allowed, _ := ipranges.Parse(setting, c.PrivateNetworks)
	dialer := &net.Dialer{Timeout: dialTimeout, Control: func(_, address string, _ syscall.RawConn) error {
		to, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if ip := to.Addr().Unmap().WithZone(""); !public(ip) && !allowed.Contain(ip) {
			return fmt.Errorf("%s: %w", ip, ErrPrivate)
		}
		return nil
	}}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext: dialer.DialContext, ForceAttemptHTTP2: true, TLSHandshakeTimeout: dialTimeout,
			MaxIdleConns: 100, IdleConnTimeout: 90 * time.Second, MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

var (
	// notPublic is what IANA reserved in IPv4 for other uses than the internet:
	// https://www.iana.org/assignments/iana-ipv4-special-registry
	notPublic = ipranges.Must("0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/3")
	// In IPv6, only this is the internet, apart from what is in it for other uses or leads to
	// an IPv4 address: https://www.iana.org/assignments/iana-ipv6-special-registry
	publicIPv6    = ipranges.Must("2000::/3")
	notPublicIPv6 = ipranges.Must("2001::/23", "2001:db8::/32", "2002::/16", "3fff::/20")
)

func public(ip netip.Addr) bool {
	if ip.Is4() {
		return !notPublic.Contain(ip)
	}
	return publicIPv6.Contain(ip) && !notPublicIPv6.Contain(ip)
}
