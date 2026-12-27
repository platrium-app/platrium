package safehttp

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestWhatIsPublic(t *testing.T) {
	for address, want := range map[string]bool{
		"1.1.1.1": true, "172.32.0.1": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.1.2.3": false, "172.31.0.1": false, "192.168.1.1": false, "169.254.169.254": false,
		"100.64.0.1": false, "0.0.0.0": false, "224.0.0.1": false, "255.255.255.255": false,
		"::1": false, "::": false, "fe80::1": false, "fd00:ec2::254": false, "ff02::1": false,
		"64:ff9b::a00:1": false, "2002:a00:1::": false, "2001:0:a00:1::": false, "2001:db8::1": false,
	} {
		if got := public(netip.MustParseAddr(address)); got != want {
			t.Errorf("%s is public: %t", address, got)
		}
	}
}

func TestPrivateAddressesHaveToBeAllowed(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/away" {
			http.Redirect(w, r, "http://[::1]:1/", http.StatusFound)
		}
	}))
	defer s.Close()
	byName := strings.Replace(s.URL, "127.0.0.1", "localhost", 1)
	for _, address := range []string{s.URL, byName, strings.Replace(s.URL, "127.0.0.1", "[::ffff:127.0.0.1]", 1)} {
		if _, err := (Config{}).Client(time.Second).Get(address); !errors.Is(err, ErrPrivate) {
			t.Errorf("%s: %v", address, err)
		}
	}
	c := Config{PrivateNetworks: []string{"127.0.0.1"}}
	for _, address := range []string{s.URL, byName} {
		res, err := c.Client(time.Second).Get(address)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
	}
	if _, err := c.Client(time.Second).Get(s.URL + "/away"); !errors.Is(err, ErrPrivate) {
		t.Errorf("a redirect to another private address: %v", err)
	}
}

func TestSettingsThatMakeNoSense(t *testing.T) {
	for _, s := range []string{"idp.internal", "10.0.0.0/40", "0.0.0.0/0"} {
		if problems := (Config{PrivateNetworks: []string{s}}).Check(); len(problems) != 1 {
			t.Errorf("%q: %v", s, problems)
		}
	}
}
