package ratelimit

import (
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"github.com/go-chi/httprate"
)

// Config says which proxies are in front of the engine.
type Config struct {
	TrustedProxies []string `env:"TRUSTED_PROXIES" help:"The addresses of the proxies in front of the engine, such as 10.0.0.0/8,192.168.1.5. Only what they say about who made a request is believed."`
}

// Check returns what is wrong with the settings.
func (c Config) Check() []string {
	_, problems := c.proxies()
	return problems
}

func (c Config) proxies() (proxies []netip.Prefix, problems []string) {
	for _, s := range c.TrustedProxies {
		s = strings.TrimSpace(s)
		p, err := netip.ParsePrefix(s)
		if addr, addrErr := netip.ParseAddr(s); addrErr == nil {
			p, err = netip.PrefixFrom(addr, addr.BitLen()), nil
		}
		switch {
		case err != nil:
			problems = append(problems, fmt.Sprintf("TRUSTED_PROXIES has %q, which isn't an address or a range such as 10.0.0.0/8.", s))
		case p.Bits() == 0:
			problems = append(problems, fmt.Sprintf("TRUSTED_PROXIES has %s, which is everyone. Name only your proxies.", s))
		default:
			proxies = append(proxies, p)
		}
	}
	return proxies, problems
}

// addresses finds out who made a request.
type addresses struct {
	proxies []netip.Prefix
	hint    sync.Once
}

const forwardedFor = "X-Forwarded-For"

// of returns the address a request came from. Every proxy adds the one it got the request
// from to the end of X-Forwarded-For, and what is before that may be made up. So this reads
// it from the end, for as long as the address that it got from is a trusted proxy.
func (a *addresses) of(r *http.Request) netip.Addr {
	from := parseAddr(r.RemoteAddr)
	if !a.trusted(from) {
		if len(r.Header[forwardedFor]) > 0 {
			a.hint.Do(func() {
				log.Printf("ratelimit: a request from %s names another address in %s. If that is your proxy, add it to TRUSTED_PROXIES, or everyone behind it shares the limits for signing in.", from, forwardedFor)
			})
		}
		return from
	}
	hops := strings.Split(strings.Join(r.Header[forwardedFor], ","), ",")
	for _, hop := range slices.Backward(hops) {
		before := parseAddr(strings.TrimSpace(hop))
		if !before.IsValid() {
			break
		}
		if from = before; !a.trusted(from) {
			break
		}
	}
	return from
}

func (a *addresses) trusted(addr netip.Addr) bool {
	return slices.ContainsFunc(a.proxies, func(p netip.Prefix) bool { return p.Contains(addr) })
}

// key is what requests are counted by. Of an IPv6 address it is the network, since one
// person has all of it.
func (a *addresses) key(r *http.Request) (string, error) {
	return httprate.CanonicalizeIP(a.of(r).String()), nil
}

// parseAddr reads an address that may have a port.
func parseAddr(s string) netip.Addr {
	if withPort, err := netip.ParseAddrPort(s); err == nil {
		return withPort.Addr().Unmap().WithZone("")
	}
	addr, _ := netip.ParseAddr(strings.Trim(s, "[]"))
	return addr.Unmap().WithZone("")
}
