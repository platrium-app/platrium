// Package audittest records events in memory for tests.
package audittest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"testing"

	"platrium/internal/audit"
)

// Recorder keeps the events that it gets.
type Recorder struct {
	mu     sync.Mutex
	events []audit.Event
	// Err is what Record returns instead of taking events.
	Err error
}

func (*Recorder) Wants(string) bool { return true }

func (r *Recorder) Record(_ context.Context, events ...audit.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Err != nil {
		return r.Err
	}
	r.events = append(r.events, events...)
	return nil
}

// Fail has the recorder refuse everything from now on, or nothing if err is nil.
func (r *Recorder) Fail(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Err = err
}

// Take returns the events since the last call.
func (r *Recorder) Take() []audit.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	taken := r.events
	r.events = nil
	return taken
}

// JSON returns events as text, to look for what must not be in them.
func JSON(events []audit.Event) string {
	raw, _ := json.Marshal(events)
	return string(raw)
}

// Address is where the requests of Context come from.
const Address = "203.0.113.9"

// Context returns the context of a request whose events go to a recorder.
func Context(t *testing.T, r audit.Recorder) context.Context {
	t.Helper()
	var ctx context.Context
	h := Middleware(r)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { ctx = r.Context() }))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	req.Header.Set("User-Agent", "a test")
	h.ServeHTTP(httptest.NewRecorder(), req)
	return ctx
}

// Middleware has the events of requests go to a recorder.
func Middleware(r audit.Recorder) func(http.Handler) http.Handler {
	return audit.New(r).Middleware(func(*http.Request) netip.Addr { return netip.MustParseAddr(Address) }, (*http.Request).UserAgent)
}
