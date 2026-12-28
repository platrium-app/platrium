// Package clientaddr finds out which address a request came from, also behind proxies.
package clientaddr

import (
	"log"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"platrium/pkg/ipranges"
)

// Config says which proxies are in front of the engine.
type Config struct {
	TrustedProxies []string `env:"TRUSTED_PROXIES" help:"The addresses of the proxies in front of the engine, such as 10.0.0.0/8,192.168.1.5. Only what they say about who made a request is believed."`
}

// Check returns what is wrong with the settings.
func (c Config) Check() []string {
	_, problems := ipranges.Parse("TRUSTED_PROXIES", c.TrustedProxies)
	return problems
}

// Finder finds out who made a request.
type Finder struct {
	proxies ipranges.Ranges
	hint    sync.Once
}

// New expects a config that passed its Check.
func New(c Config) *Finder {
	proxies, _ := ipranges.Parse("TRUSTED_PROXIES", c.TrustedProxies)
	return &Finder{proxies: proxies}
}

const (
	forwardedFor = "X-Forwarded-For"
	// forwardedProgram is what Conduit, which makes requests of its own for others, says about
	// the program that asked it.
	forwardedProgram = "X-Forwarded-User-Agent"
)

// Of returns the address a request came from. Every proxy adds the one it got the request
// from to the end of X-Forwarded-For, and what is before that may be made up. So this reads
// it from the end, for as long as the address that it got from is a trusted proxy.
func (f *Finder) Of(r *http.Request) netip.Addr {
	from := parseAddr(r.RemoteAddr)
	if !f.proxies.Contain(from) {
		if len(r.Header[forwardedFor]) > 0 {
			f.hint.Do(func() {
				log.Printf("a request from %s names another address in %s. If that is your proxy, add it to TRUSTED_PROXIES, or everyone behind it shares the limits for signing in, and the audit log has its address.", from, forwardedFor)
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
		if from = before; !f.proxies.Contain(from) {
			break
		}
	}
	return from
}

// Program returns what a request came from calls itself.
func (f *Finder) Program(r *http.Request) string {
	if said := r.Header.Get(forwardedProgram); said != "" && f.proxies.Contain(parseAddr(r.RemoteAddr)) {
		return said
	}
	return r.UserAgent()
}

// parseAddr reads an address that may have a port.
func parseAddr(s string) netip.Addr {
	if withPort, err := netip.ParseAddrPort(s); err == nil {
		return withPort.Addr().Unmap().WithZone("")
	}
	addr, _ := netip.ParseAddr(strings.Trim(s, "[]"))
	return addr.Unmap().WithZone("")
}
