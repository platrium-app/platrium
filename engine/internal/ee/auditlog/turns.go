//go:build ee

package auditlog

import (
	"sync"
	"time"
)

const (
	// After a failure, one request is tried after a time that doubles between these two.
	retryAfter, retryAtMost = 10 * time.Second, 15 * time.Minute
	// busyFor is when to look again if it isn't an organization's turn.
	busyFor = 2 * time.Second
	// slowAfter is how long a request may take before its destination counts as slow.
	slowAfter = 2 * time.Second
)

// turns decides which organizations a process sends for at the same time. Each has one turn, so
// one with a lot to send, or with a slow destination, leaves the others alone. All slow ones
// together get half of what is sent at once. One whose destination doesn't work waits.
type turns struct {
	mu   sync.Mutex
	of   map[string]*turn // by organization
	slow int              // turns that slow destinations have right now
}

type turn struct {
	busy, slow bool
	failures   int
	next       time.Time
}

func (t *turns) get(tenantID string) *turn {
	if t.of[tenantID] == nil {
		t.of[tenantID] = &turn{}
	}
	return t.of[tenantID]
}

// begin takes the turn of an organization, or returns how long to wait before asking again.
func (t *turns) begin(tenantID string, now time.Time) (wait time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	o := t.get(tenantID)
	switch {
	case o.failures > 0 && o.next.After(now):
		return o.next.Sub(now)
	case o.busy || o.slow && t.slow >= sendAtOnce/2:
		return busyFor
	}
	o.busy = true
	if o.slow {
		t.slow++
	}
	return 0
}

// end gives the turn back. After a failure it returns how long to wait before the next one.
func (t *turns) end(tenantID string, now time.Time, failed, slow bool) (wait time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	o := t.get(tenantID)
	if o.slow {
		t.slow--
	}
	o.busy, o.slow = false, slow
	if !failed {
		o.failures = 0
		return 0
	}
	wait = min(retryAfter<<min(o.failures, 10), retryAtMost)
	o.failures++
	o.next = now.Add(wait)
	return wait
}

// works says that a destination works, because somebody just tried it.
func (t *turns) works(tenantID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.get(tenantID).failures = 0
}
