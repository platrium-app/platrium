// Package queuetest checks that a queue driver does what the controller and the
// worker rely on. Every driver runs it in its tests.
package queuetest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"platrium/internal/infra/queue"
)

const (
	patience = 20 * time.Second
	// long is a time to hide messages for that no test outlasts.
	long = time.Minute
	// short is for requests that are given up. A broker may still hand the next message to
	// one, and it has to come back while a test waits for it.
	short = 5 * time.Second
	// tooOften is more often than any driver may hand out a message that keeps failing.
	tooOften = 100
)

// Run tests a driver. open returns a broker without any queues.
func Run(t *testing.T, open func(t *testing.T) queue.Broker) {
	created := func(t *testing.T) queue.Queue {
		t.Helper()
		q := open(t).Queue("platrium-test-queue_1")
		if _, err := q.Create(t.Context()); err != nil {
			t.Fatal(err)
		}
		return q
	}

	// Otherwise each engine would register something else.
	t.Run("a queue always has the same attributes", func(t *testing.T) {
		b := open(t)
		first, err := b.Queue("same").Create(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		again, err := b.Queue("same").Create(t.Context())
		if err != nil || !maps.Equal(first, again) {
			t.Errorf("%v, then %v, %v", first, again, err)
		}
	})

	t.Run("attributes that nobody knows are refused", func(t *testing.T) {
		b := open(t)
		for _, a := range []queue.Attributes{nil, {}, {"no_driver_has_this": "x"}} {
			if _, err := b.External(a); err == nil {
				t.Errorf("%v were taken", a)
			}
		}
	})

	t.Run("creating a queue at once and again", func(t *testing.T) {
		b := open(t)
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				q := b.Queue("same")
				if _, err := q.Create(t.Context()); err != nil {
					t.Errorf("creating: %v", err)
				} else if err := q.Publish(t.Context(), []byte("a")); err != nil {
					t.Errorf("publishing right after creating: %v", err)
				}
			})
		}
		wg.Wait()
		if _, err := b.Queue("same").Create(t.Context()); err != nil {
			t.Errorf("creating it again: %v", err)
		}
		if got := drain(t, b.Queue("same"), 8, 10); len(got) != 8 {
			t.Errorf("%d messages are left, want 8", len(got))
		}
	})

	t.Run("queues are apart", func(t *testing.T) {
		b := open(t)
		for _, name := range []string{"one", "two"} {
			if _, err := b.Queue(name).Create(t.Context()); err != nil {
				t.Fatal(err)
			}
			publish(t, b.Queue(name), "for "+name)
		}
		for _, name := range []string{"one", "two"} {
			if got := drain(t, b.Queue(name), 1, 10); !slices.Equal(got, []string{"for " + name}) {
				t.Errorf("%s has %q", name, got)
			}
		}
	})

	t.Run("more messages than fit in one answer", func(t *testing.T) {
		q := created(t)
		var want []string
		for i := range 25 {
			want = append(want, fmt.Sprintf("%02d", i))
		}
		publish(t, q, want...)
		got := drain(t, q, len(want), 1000)
		slices.Sort(got) // no order is promised
		if !slices.Equal(got, want) {
			t.Errorf("got %q", got)
		}
	})

	t.Run("no more than the limit", func(t *testing.T) {
		q := created(t)
		publish(t, q, "a", "b", "c")
		if msgs := receive(t, q, 2, long); len(msgs) > 2 {
			t.Errorf("got %d messages", len(msgs))
		}
	})

	t.Run("receiving waits for a message", func(t *testing.T) {
		q := created(t)
		empty(t, q)
		time.AfterFunc(50*time.Millisecond, func() { _ = q.Publish(context.Background(), []byte("late")) })
		if msgs := receive(t, q, 5, long); string(msgs[0].Body) != "late" {
			t.Errorf("got %q", msgs[0].Body)
		}
	})

	// A worker that crashed never says that it is done.
	t.Run("a message that is not done comes back", func(t *testing.T) {
		q := created(t)
		publish(t, q, "a")
		receive(t, q, 1, time.Second)
		msgs := receive(t, q, 1, long)
		if string(msgs[0].Body) != "a" || msgs[0].Attempt != 2 {
			t.Errorf("got %q, attempt %d", msgs[0].Body, msgs[0].Attempt)
		}
		if err := q.Hide(t.Context(), msgs, 0); err != nil { // put back
			t.Fatal(err)
		}
		msgs = receive(t, q, 1, time.Second)
		if err := q.Hide(t.Context(), msgs, long); err != nil { // still working
			t.Fatal(err)
		}
		time.Sleep(1200 * time.Millisecond)
		empty(t, q)
		for range 2 { // twice is harmless
			if err := q.Done(t.Context(), msgs); err != nil {
				t.Errorf("done: %v", err)
			}
		}
		empty(t, q)
	})

	t.Run("publishing and waiting", func(t *testing.T) {
		q := created(t)
		published := make(chan error, 1)
		go func() { published <- q.PublishAndWait(context.Background(), []byte("a")) }()
		if err := q.Done(t.Context(), receive(t, q, 1, long)); err != nil {
			t.Fatal(err)
		}
		if err := <-published; err != nil {
			t.Error(err)
		}

		// Whoever gives up waiting leaves the message behind.
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := q.PublishAndWait(ctx, []byte("b")); err != nil && !errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
		if msgs := receive(t, q, 1, long); string(msgs[0].Body) != "b" {
			t.Errorf("got %q", msgs[0].Body)
		}
	})

	t.Run("giving up on a message", func(t *testing.T) {
		q := created(t)
		publish(t, q, "bad")
		for i := 1; ; i++ {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			msgs, err := q.Receive(ctx, 1, short, queue.MaxAttempts)
			cancel()
			if errors.Is(err, context.DeadlineExceeded) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if i > tooOften {
				t.Fatalf("still handed out after %d attempts", i)
			}
			if err := q.Hide(t.Context(), msgs, 0); err != nil {
				t.Fatal(err)
			}
		}
		publish(t, q, "good")
		if got := drain(t, q, 1, 5); !slices.Equal(got, []string{"good"}) {
			t.Errorf("got %q", got)
		}
	})

	t.Run("never giving up", func(t *testing.T) {
		q := created(t)
		publish(t, q, "a")
		for i := range queue.MaxAttempts + 2 {
			ctx, cancel := context.WithTimeout(t.Context(), patience)
			msgs, err := q.Receive(ctx, 1, short, 0)
			cancel()
			if err != nil || msgs[0].Attempt != i+1 {
				t.Fatalf("attempt %d: %+v, %v", i+1, msgs, err)
			}
			if err := q.Hide(t.Context(), msgs, 0); err != nil {
				t.Fatal(err)
			}
		}
	})

	t.Run("checking and deleting", func(t *testing.T) {
		q := created(t)
		if err := q.Check(t.Context()); err != nil {
			t.Errorf("checking: %v", err)
		}
		counts := func(want queue.Stats) {
			t.Helper()
			if got, err := q.Stats(t.Context()); err != nil || got != want {
				t.Errorf("counted %+v, %v, want %+v", got, err, want)
			}
		}
		counts(queue.Stats{})
		publish(t, q, "a", "b")
		counts(queue.Stats{Waiting: 2})
		msgs, err := q.Receive(t.Context(), 1, time.Minute, queue.MaxAttempts)
		if err != nil {
			t.Fatal(err)
		}
		counts(queue.Stats{Waiting: 1, Hidden: 1}) // somebody is working on it
		if err := q.Done(t.Context(), msgs); err != nil {
			t.Fatal(err)
		}
		counts(queue.Stats{Waiting: 1})
		for range 2 { // the second time there is none
			if err := q.Delete(t.Context()); err != nil {
				t.Errorf("deleting: %v", err)
			}
		}
		if _, err := q.Create(t.Context()); err != nil {
			t.Fatal(err)
		}
		empty(t, q)
	})

	t.Run("the largest message and unusual text", func(t *testing.T) {
		q := created(t)
		for _, body := range []string{strings.Repeat("x", queue.MaxBody), "{\"a\":\"<&> é 漢字 🎉\"}\n\t\"\\"} {
			publish(t, q, body)
			if got := drain(t, q, 1, 1); got[0] != body {
				t.Errorf("a message of %d bytes came back as %d other ones", len(body), len(got[0]))
			}
		}
	})
}

func publish(t *testing.T, q queue.Queue, bodies ...string) {
	t.Helper()
	for _, b := range bodies {
		if err := q.Publish(t.Context(), []byte(b)); err != nil {
			t.Fatal(err)
		}
	}
}

func receive(t *testing.T, q queue.Queue, limit int, hide time.Duration) []queue.Message {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	msgs, err := q.Receive(ctx, limit, hide, queue.MaxAttempts)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) == 0 {
		t.Fatal("receiving returned without messages")
	}
	return msgs
}

// drain takes n messages, or more if there are, and says that they are done.
func drain(t *testing.T, q queue.Queue, n, limit int) []string {
	t.Helper()
	var out []string
	for len(out) < n {
		msgs := receive(t, q, limit, long)
		for _, m := range msgs {
			out = append(out, string(m.Body))
		}
		if err := q.Done(t.Context(), msgs); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// empty checks that nothing can be received right now.
func empty(t *testing.T, q queue.Queue) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if msgs, err := q.Receive(ctx, 10, short, queue.MaxAttempts); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("received %d messages, %v", len(msgs), err)
	}
}
