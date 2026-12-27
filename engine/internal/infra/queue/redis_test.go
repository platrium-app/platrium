package queue_test

import (
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"platrium/internal/connectors/redis"
	"platrium/internal/connectors/redis/queuesupport"
	"platrium/internal/connectors/redis/redistest"
	"platrium/internal/infra/queue"
)

func redisQueue(t *testing.T) (q queue.Queue, name string) {
	t.Helper()
	b, err := queue.Config{RedisURL: redistest.URL(t)}.Backends(true).Drivers[queue.Redis].Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	name = rand.Text()
	q = b.Queue(name)
	if _, err := q.Create(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = q.Delete(t.Context()) })
	return q, name
}

// A worker that was thought to be dead must not finish what another one has by now.
func TestRedisLateWorker(t *testing.T) {
	q, _ := redisQueue(t)
	if err := q.Publish(t.Context(), []byte("a")); err != nil {
		t.Fatal(err)
	}
	late, err := q.Receive(t.Context(), 1, 50*time.Millisecond, queue.MaxAttempts)
	if err != nil {
		t.Fatal(err)
	}
	now, err := q.Receive(t.Context(), 1, 300*time.Millisecond, queue.MaxAttempts)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(q.Hide(t.Context(), late, time.Hour), q.Done(t.Context(), late)); err != nil {
		t.Fatal(err)
	}
	again, err := q.Receive(t.Context(), 1, time.Minute, queue.MaxAttempts)
	if err != nil || again[0].Attempt != now[0].Attempt+1 {
		t.Errorf("got %v, %v", again, err)
	}
}

func TestRedisManyWorkers(t *testing.T) {
	q, _ := redisQueue(t)
	const messages, workers = 2000, 8
	var publishing, working sync.WaitGroup
	for i := range workers {
		publishing.Go(func() {
			for n := i; n < messages; n += workers {
				if err := q.Publish(t.Context(), fmt.Append(nil, n)); err != nil {
					t.Error(err)
				}
			}
		})
	}
	var mu sync.Mutex
	seen := map[string]int{}
	enough := make(chan struct{})
	for range workers {
		working.Go(func() {
			for {
				select {
				case <-enough:
					return
				default:
				}
				msgs, err := q.Receive(t.Context(), 7, time.Minute, queue.MaxAttempts)
				if err != nil {
					return // it was deleted
				}
				if err := q.Done(t.Context(), msgs); err != nil {
					t.Error(err)
				}
				mu.Lock()
				for _, m := range msgs {
					seen[string(m.Body)]++
				}
				if len(seen) == messages {
					select {
					case <-enough:
					default:
						close(enough)
					}
				}
				mu.Unlock()
			}
		})
	}
	publishing.Wait()
	select {
	case <-enough:
	case <-time.After(30 * time.Second):
		t.Error("not everything arrived")
	}
	_ = q.Delete(t.Context())
	working.Wait()
	if len(seen) != messages {
		t.Errorf("%d messages arrived, want %d", len(seen), messages)
	}
	for body, n := range seen {
		if n != 1 {
			t.Errorf("%s arrived %d times", body, n)
		}
	}
}

// Redis lost everything. Whoever reads the queue finds out, and publishing makes it again.
func TestRedisLostTheQueue(t *testing.T) {
	q, name := redisQueue(t)
	client, err := redisconn.Open(t.Context(), redistest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan error, 1)
	go func() {
		_, err := q.Receive(t.Context(), 1, time.Minute, queue.MaxAttempts)
		got <- err
	}()
	time.Sleep(50 * time.Millisecond)
	k := queuesupport.KeysOf(name)
	if err := client.Del(t.Context(), k.Exists, k.Due, k.Body, k.Tries).Err(); err != nil {
		t.Fatal(err)
	}
	if err := <-got; !errors.Is(err, queue.ErrGone) {
		t.Errorf("receiving: %v", err)
	}
	if err := q.Check(t.Context()); !errors.Is(err, queue.ErrGone) {
		t.Errorf("checking: %v", err)
	}
	if err := q.Publish(t.Context(), []byte("a")); err != nil {
		t.Fatal(err)
	}
	if msgs, err := q.Receive(t.Context(), 1, time.Minute, queue.MaxAttempts); err != nil || len(msgs) != 1 {
		t.Errorf("%v, %v", msgs, err)
	}
}

func TestRedisWarning(t *testing.T) {
	q, _ := redisQueue(t)
	if _, err := q.(queue.Warner).Warning(t.Context()); err != nil {
		t.Error(err)
	}
}
