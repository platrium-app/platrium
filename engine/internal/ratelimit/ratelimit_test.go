package ratelimit

import (
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"platrium/internal/clientaddr"
	"platrium/internal/connectors/redis"
	"platrium/internal/connectors/redis/redistest"
)

func try(h http.Handler, address string) int {
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.RemoteAddr = address + ":1234"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

var ok = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})

func TestInProcess(t *testing.T) {
	h := New(clientaddr.New(clientaddr.Config{}), nil, "a").ByIP("login", 2, time.Hour)(ok)
	for i, want := range []int{200, 200, 429} {
		if got := try(h, "192.0.2.1"); got != want {
			t.Errorf("request %d: %d, want %d", i, got, want)
		}
	}
}

// More engines don't mean more tries.
func TestEnginesCountTogether(t *testing.T) {
	client, err := redisconn.Open(t.Context(), redistest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	name := rand.Text()
	one, two := New(clientaddr.New(clientaddr.Config{}), client, name).ByIP("login", 4, time.Hour)(ok), New(clientaddr.New(clientaddr.Config{}), client, name).ByIP("login", 4, time.Hour)(ok)
	for i := range 4 {
		if got := try([]http.Handler{one, two}[i%2], "192.0.2.1"); got != 200 {
			t.Fatalf("request %d: %d", i, got)
		}
	}
	for _, h := range []http.Handler{one, two} {
		if got := try(h, "192.0.2.1"); got != 429 {
			t.Errorf("one more: %d", got)
		}
	}
	if got := try(one, "192.0.2.2"); got != 200 {
		t.Errorf("another address: %d", got)
	}
	if got := try(New(clientaddr.New(clientaddr.Config{}), client, name).ByIP("token", 4, time.Hour)(ok), "192.0.2.1"); got != 200 {
		t.Errorf("another limit: %d", got)
	}
}

func TestForgedAddressesShareTheLimit(t *testing.T) {
	for name, test := range map[string]struct {
		from string
		want int
	}{
		"untrusted": {"203.0.113.9:1", http.StatusTooManyRequests},
		"trusted":   {"10.0.0.1:1", http.StatusOK},
	} {
		h := New(clientaddr.New(clientaddr.Config{TrustedProxies: []string{"10.0.0.0/8"}}), nil, "a").ByIP("login", 1, time.Hour)(ok)
		var last int
		for _, forwarded := range []string{"198.51.100.1", "198.51.100.2"} {
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.RemoteAddr = test.from
			r.Header.Set("X-Forwarded-For", forwarded)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			last = w.Code
		}
		if last != test.want {
			t.Errorf("%s: %d, want %d", name, last, test.want)
		}
	}
}
