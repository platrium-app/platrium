package worker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"platrium/internal/infra/queue"
)

type streamJob func(ctx context.Context, msgs []queue.Message) error

func (streamJob) JobName() string { return "stream_test" }

func (j streamJob) Handle(ctx context.Context, msgs []queue.Message) error { return j(ctx, msgs) }

// startStream runs a job for the messages of a new queue.
func startStream(t *testing.T, batch int, job streamJob) (q queue.Queue, stop func()) {
	t.Helper()
	q, err := queue.NewMemory().Open(t.Context(), "test")
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := NewJobController(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := New(jobs, OnMessages(q, batch, job))
	w.messageLease, w.minRetry = 60*time.Millisecond, 5*time.Millisecond
	return q, start(t, w)
}

func sendAndWait(t *testing.T, q queue.Queue, body string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := q.SendAndWait(ctx, []byte(body)); err != nil {
		t.Fatalf("%s: %v", body, err)
	}
}

func TestMessagesThatPileUpAreHandledTogether(t *testing.T) {
	sizes, release := make(chan int, 10), make(chan struct{})
	q, _ := startStream(t, 3, func(_ context.Context, msgs []queue.Message) error {
		sizes <- len(msgs)
		<-release
		return nil
	})
	if err := q.Send(t.Context(), []byte("first")); err != nil {
		t.Fatal(err)
	}
	if n := <-sizes; n != 1 {
		t.Fatalf("the first batch has %d", n)
	}
	for range 4 {
		if err := q.Send(t.Context(), []byte("more")); err != nil {
			t.Fatal(err)
		}
	}
	close(release)
	if a, b := <-sizes, <-sizes; a != 3 || b != 1 {
		t.Errorf("batches of %d and %d, want 3 and 1", a, b)
	}
}

func TestFailedMessagesAreTriedAgain(t *testing.T) {
	var runs atomic.Int32
	q, _ := startStream(t, 10, func(context.Context, []queue.Message) error {
		switch runs.Add(1) {
		case 1:
			return errors.New("it broke")
		case 2:
			panic("it broke badly")
		}
		return nil
	})
	sendAndWait(t, q, "a")
	if n := runs.Load(); n != 3 {
		t.Errorf("handled %d times, want 3", n)
	}
}

// While a job works on a message, nobody else may get it.
func TestALongRunKeepsItsMessages(t *testing.T) {
	var runs atomic.Int32
	q, _ := startStream(t, 1, func(context.Context, []queue.Message) error {
		runs.Add(1)
		time.Sleep(300 * time.Millisecond) // five times the lease
		return nil
	})
	sent := make(chan struct{})
	go func() { defer close(sent); sendAndWait(t, q, "a") }()
	time.Sleep(20 * time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if msgs, err := q.Receive(ctx, 1, time.Minute); err == nil {
		t.Errorf("somebody else got %d messages", len(msgs))
	}
	<-sent
	if n := runs.Load(); n != 1 {
		t.Errorf("handled %d times", n)
	}
}

func TestStoppingLetsABatchFinish(t *testing.T) {
	started := make(chan struct{})
	q, stop := startStream(t, 1, func(ctx context.Context, _ []queue.Message) error {
		close(started)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
			return nil
		}
	})
	sent := make(chan error, 1)
	go func() { sent <- q.SendAndWait(context.Background(), []byte("a")) }()
	<-started
	stop()
	select {
	case err := <-sent:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(time.Second):
		t.Error("the batch was not finished")
	}
}
