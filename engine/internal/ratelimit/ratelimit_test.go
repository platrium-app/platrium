package ratelimit

import (
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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
	h := New(Config{}, nil, "a").ByIP("login", 2, time.Hour)(ok)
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
	one, two := New(Config{}, client, name).ByIP("login", 4, time.Hour)(ok), New(Config{}, client, name).ByIP("login", 4, time.Hour)(ok)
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
	if got := try(New(Config{}, client, name).ByIP("token", 4, time.Hour)(ok), "192.0.2.1"); got != 200 {
		t.Errorf("another limit: %d", got)
	}
}
