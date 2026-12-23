package queue

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

func open(t *testing.T) Queue {
	t.Helper()
	b, err := Open(t.Context(), Config{Broker: "memory"})
	if err != nil {
		t.Fatal(err)
	}
	q, err := b.Open(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := b.Open(t.Context(), "test"); again != q {
		t.Error("the same name must be the same queue")
	}
	return q
}

func send(t *testing.T, q Queue, bodies ...string) {
	t.Helper()
	for _, b := range bodies {
		if err := q.Send(t.Context(), []byte(b)); err != nil {
			t.Fatal(err)
		}
	}
}

func receive(t *testing.T, q Queue, limit int, hide time.Duration) []Message {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	msgs, err := q.Receive(ctx, limit, hide)
	if err != nil {
		t.Fatal(err)
	}
	return msgs
}

func bodies(msgs []Message) []string {
	var out []string
	for _, m := range msgs {
		out = append(out, string(m.Body))
	}
	return out
}

// empty checks that nothing can be received right now.
func empty(t *testing.T, q Queue) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if msgs, err := q.Receive(ctx, 10, time.Minute); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("received %v, %v", bodies(msgs), err)
	}
}

func TestMessagesComeInOrderAndOnce(t *testing.T) {
	q := open(t)
	send(t, q, "a", "b", "c")
	if got := bodies(receive(t, q, 2, time.Minute)); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("got %v", got)
	}
	if got := bodies(receive(t, q, 2, time.Minute)); !slices.Equal(got, []string{"c"}) {
		t.Errorf("got %v", got)
	}
	empty(t, q)
}

func TestReceiveWaitsForAMessage(t *testing.T) {
	q := open(t)
	time.AfterFunc(20*time.Millisecond, func() { _ = q.Send(context.Background(), []byte("late")) })
	if got := bodies(receive(t, q, 5, time.Minute)); !slices.Equal(got, []string{"late"}) {
		t.Errorf("got %v", got)
	}
}

// A worker that crashed never says that it is done.
func TestAMessageThatIsNotDoneComesBack(t *testing.T) {
	q := open(t)
	send(t, q, "a")
	receive(t, q, 1, 20*time.Millisecond)
	msgs := receive(t, q, 1, time.Minute)
	if len(msgs) != 1 || msgs[0].Attempt != 2 {
		t.Fatalf("got %+v", msgs)
	}

	if err := q.Hide(t.Context(), msgs, 0); err != nil { // put back
		t.Fatal(err)
	}
	if msgs = receive(t, q, 1, 30*time.Millisecond); msgs[0].Attempt != 3 {
		t.Errorf("got %+v", msgs)
	}
	if err := q.Hide(t.Context(), msgs, time.Minute); err != nil { // still working
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond)
	empty(t, q)

	for range 2 { // twice is harmless
		if err := q.Done(t.Context(), msgs); err != nil {
			t.Fatal(err)
		}
	}
	if err := q.Hide(t.Context(), msgs, 0); err != nil {
		t.Fatal(err)
	}
	empty(t, q)
}

func TestSendAndWait(t *testing.T) {
	q := open(t)
	sent := make(chan error, 1)
	go func() { sent <- q.SendAndWait(context.Background(), []byte("a")) }()
	msgs := receive(t, q, 1, time.Minute)
	select {
	case err := <-sent:
		t.Fatalf("returned before the message was done: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	if err := q.Done(t.Context(), msgs); err != nil {
		t.Fatal(err)
	}
	if err := <-sent; err != nil {
		t.Error(err)
	}

	// Whoever gives up waiting leaves the message behind.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if err := q.SendAndWait(ctx, []byte("b")); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	if got := bodies(receive(t, q, 1, time.Minute)); !slices.Equal(got, []string{"b"}) {
		t.Errorf("got %v", got)
	}
}

func TestAMessageThatKeepsFailingIsGivenUpOn(t *testing.T) {
	q := open(t)
	sent := make(chan error, 1)
	go func() { sent <- q.SendAndWait(context.Background(), []byte("bad")) }()
	for i := range maxAttempts {
		msgs := receive(t, q, 1, time.Minute)
		if msgs[0].Attempt != i+1 {
			t.Fatalf("attempt %d, want %d", msgs[0].Attempt, i+1)
		}
		if err := q.Hide(t.Context(), msgs, 0); err != nil {
			t.Fatal(err)
		}
	}
	send(t, q, "good")
	if got := bodies(receive(t, q, 5, time.Minute)); !slices.Equal(got, []string{"good"}) {
		t.Errorf("got %v", got)
	}
	if err := <-sent; !errors.Is(err, ErrDropped) {
		t.Errorf("got %v", err)
	}
}

func TestManyReadersShareTheWork(t *testing.T) {
	q := open(t)
	const n = 2000
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var mu sync.Mutex
	seen := map[string]int{}
	var readers, writers sync.WaitGroup
	for range 8 {
		readers.Go(func() {
			for {
				msgs, err := q.Receive(ctx, 7, time.Minute)
				if err != nil {
					return
				}
				mu.Lock()
				for _, m := range msgs {
					seen[string(m.Body)]++
				}
				mu.Unlock()
				_ = q.Done(ctx, msgs)
			}
		})
	}
	for w := range 4 {
		writers.Go(func() {
			for i := range n / 4 {
				if i%10 != 0 {
					_ = q.Send(ctx, fmt.Append(nil, w, "-", i))
				} else if err := q.SendAndWait(ctx, fmt.Append(nil, w, "-", i)); err != nil {
					t.Error(err)
				}
			}
		})
	}
	writers.Wait()
	for {
		mu.Lock()
		got := len(seen)
		mu.Unlock()
		if got == n || ctx.Err() != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	readers.Wait()
	if len(seen) != n {
		t.Errorf("%d messages arrived, want %d", len(seen), n)
	}
	for body, times := range seen {
		if times != 1 {
			t.Errorf("%s arrived %d times", body, times)
		}
	}
}
