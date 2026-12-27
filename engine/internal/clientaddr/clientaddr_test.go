package clientaddr

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAddressBehindProxies(t *testing.T) {
	c := Config{TrustedProxies: []string{"10.0.0.0/8", " 192.0.2.7", "fd00::/8"}}
	if problems := c.Check(); problems != nil {
		t.Fatal(problems)
	}
	a := New(c)
	for _, test := range []struct {
		name, from string
		header     []string
		want       string
	}{
		{"no proxy", "203.0.113.9:1", nil, "203.0.113.9"},
		{"forged without a proxy", "203.0.113.9:1", []string{"198.51.100.1"}, "203.0.113.9"},
		{"forged with a proxy's address", "203.0.113.9:1", []string{"198.51.100.1, 10.0.0.1"}, "203.0.113.9"},
		{"one proxy", "10.1.2.3:1", []string{"203.0.113.9"}, "203.0.113.9"},
		{"forged behind a proxy", "10.1.2.3:1", []string{"198.51.100.1, 203.0.113.9"}, "203.0.113.9"},
		{"several proxies", "10.1.2.3:1", []string{"198.51.100.1, 203.0.113.9, 192.0.2.7, 10.0.0.2"}, "203.0.113.9"},
		{"several headers", "10.1.2.3:1", []string{"198.51.100.1", "203.0.113.9", "192.0.2.7"}, "203.0.113.9"},
		{"with ports", "10.1.2.3:1", []string{"203.0.113.9:4711"}, "203.0.113.9"},
		{"IPv6", "[fd00::1]:1", []string{"[2001:db8::5]:80"}, "2001:db8::5"},
		{"IPv4 as IPv6", "[::ffff:10.1.2.3]:1", []string{"::ffff:203.0.113.9"}, "203.0.113.9"},
		{"nonsense", "10.1.2.3:1", []string{"203.0.113.9, unknown"}, "10.1.2.3"},
		{"no header", "10.1.2.3:1", nil, "10.1.2.3"},
		{"only proxies", "10.1.2.3:1", []string{"10.0.0.1"}, "10.0.0.1"},
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = test.from
		r.Header[forwardedFor] = test.header
		if got := a.Of(r).String(); got != test.want {
			t.Errorf("%s: %s, want %s", test.name, got, test.want)
		}
	}
}

func TestProxiesThatMakeNoSense(t *testing.T) {
	for _, s := range []string{"proxy.example.com", "10.0.0.0/33", "0.0.0.0/0", "::/0", ""} {
		if problems := (Config{TrustedProxies: []string{s}}).Check(); len(problems) != 1 {
			t.Errorf("%q: %v", s, problems)
		}
	}
}

func TestProgramBehindProxies(t *testing.T) {
	f := New(Config{TrustedProxies: []string{"10.0.0.0/8"}})
	for _, test := range []struct{ from, passedOn, want string }{
		{"10.1.2.3:1", "Word", "Word"},
		{"10.1.2.3:1", "", "conduit"},
		{"203.0.113.9:1", "Word", "conduit"}, // forged
	} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = test.from
		r.Header.Set("User-Agent", "conduit")
		if test.passedOn != "" {
			r.Header.Set(forwardedProgram, test.passedOn)
		}
		if got := f.Program(r); got != test.want {
			t.Errorf("%+v: %s", test, got)
		}
	}
}
