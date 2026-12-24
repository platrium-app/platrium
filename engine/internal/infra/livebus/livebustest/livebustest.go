// Package livebustest checks that a live bus driver does what the notifications
// broker relies on. Every driver runs it in its tests.
package livebustest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"platrium/internal/infra/livebus"
)

const patience = 20 * time.Second

// Run tests a driver. open returns the same bus twice, as two engines would open it. If
// the driver can't be shared, that may be one and the same.
func Run(t *testing.T, open func(t *testing.T) (livebus.Bus, livebus.Bus)) {
	t.Run("everybody hears every message", func(t *testing.T) {
		a, b := open(t)
		heard := []chan string{listen(t, t.Context(), a), listen(t, t.Context(), a), listen(t, t.Context(), b)}
		var want []string
		for i := range 50 {
			want = append(want, fmt.Sprintf("%02d", i))
			publish(t, []livebus.Bus{a, b}[i%2], want[i])
		}
		for i, ch := range heard {
			var got []string
			for range want {
				got = append(got, next(t, ch))
			}
			slices.Sort(got) // no order is promised
			if !slices.Equal(got, want) {
				t.Errorf("listener %d heard %q", i, got)
			}
		}
	})

	t.Run("nobody listens", func(t *testing.T) {
		a, _ := open(t)
		publish(t, a, "a")
	})

	t.Run("listening ends with its context", func(t *testing.T) {
		a, b := open(t)
		ctx, cancel := context.WithCancel(t.Context())
		gone, still := listen(t, ctx, a), listen(t, t.Context(), a)
		publish(t, b, "first")
		next(t, gone)
		next(t, still)
		cancel()
		time.Sleep(100 * time.Millisecond)
		publish(t, b, "second")
		if got := next(t, still); got != "second" {
			t.Errorf("heard %q", got)
		}
		select {
		case got := <-gone:
			t.Errorf("heard %q after the end", got)
		case <-time.After(100 * time.Millisecond):
		}
	})

	t.Run("the largest message and unusual text", func(t *testing.T) {
		a, b := open(t)
		heard := listen(t, t.Context(), b)
		for _, msg := range []string{strings.Repeat("x", livebus.MaxMessage), "{\"a\":\"<&> é 漢字 🎉\"}\n\t\"\\"} {
			publish(t, a, msg)
			if got := next(t, heard); got != msg {
				t.Errorf("a message of %d bytes came as %d other ones", len(msg), len(got))
			}
		}
		if err := a.Publish(t.Context(), make([]byte, livebus.MaxMessage+1)); err == nil {
			t.Error("a message that is too large was taken")
		}
	})
}

func listen(t *testing.T, ctx context.Context, b livebus.Bus) chan string {
	t.Helper()
	ch := make(chan string, 100)
	err := b.Listen(ctx, livebus.Listener{Hear: func(msg []byte) { ch <- string(msg) }, Missed: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func publish(t *testing.T, b livebus.Bus, msg string) {
	t.Helper()
	if err := b.Publish(t.Context(), []byte(msg)); err != nil {
		t.Fatal(err)
	}
}

func next(t *testing.T, ch chan string) string {
	t.Helper()
	select {
	case msg := <-ch:
		return msg
	case <-time.After(patience):
		t.Fatal("heard nothing")
		return ""
	}
}
