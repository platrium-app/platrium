package queue

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"platrium/internal/connectors/redis"
	"platrium/internal/connectors/redis/queuesupport"
)

// Redis is the name of the driver for Redis and Valkey.
const Redis = "redis"

const (
	// redisLook is how long a reader waits at most before it looks again, in case it wasn't
	// told about a message.
	redisLook = 5 * time.Second
	// redisBatch is how many messages one script works on. Nothing else runs meanwhile.
	redisBatch = 500
)

// redisDriver keeps queues in Redis.
type redisDriver struct{ url string }

func (redisDriver) Shareable() bool { return true }

func (d redisDriver) Check() []string { return redisconn.Check("REDIS_URL", d.url) }

func (d redisDriver) Open(ctx context.Context) (Broker, error) {
	client, err := redisconn.Open(ctx, d.url)
	if err != nil {
		return nil, err
	}
	return &redisBroker{client: client, waiting: map[string]chan struct{}{}}, nil
}

type redisBroker struct {
	client redis.UniversalClient

	mu sync.Mutex
	// wakes is the connection that hears from all queues that are read here.
	wakes *redis.PubSub
	// waiting has a channel for each of them, by the name of theirs in Redis. It is closed,
	// and replaced, when there may be something to receive.
	waiting map[string]chan struct{}
}

func (b *redisBroker) Queue(name string) Queue {
	return &redisQueue{redisBroker: b, name: name, keys: queuesupport.KeysOf(name)}
}

func (b *redisBroker) External(Attributes) (Queue, error) {
	return nil, errors.New("a queue in Redis can't belong to somebody else")
}

// changed returns what is closed when a queue may have a message.
func (b *redisBroker) changed(ctx context.Context, wake string) (<-chan struct{}, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ch, ok := b.waiting[wake]; ok {
		return ch, nil
	}
	if b.wakes == nil {
		b.wakes = b.client.Subscribe(context.Background())
		// It restores the connection by itself, and says so for every queue.
		go func(heard <-chan any) {
			for event := range heard {
				switch e := event.(type) {
				case *redis.Message:
					b.wake(e.Channel)
				case *redis.Subscription:
					b.wake(e.Channel)
				}
			}
		}(b.wakes.ChannelWithSubscriptions())
	}
	if err := b.wakes.Subscribe(ctx, wake); err != nil {
		return nil, err
	}
	b.waiting[wake] = make(chan struct{})
	return b.waiting[wake], nil
}

func (b *redisBroker) wake(channel string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ch, ok := b.waiting[channel]; ok {
		close(ch)
		b.waiting[channel] = make(chan struct{})
	}
}

type redisQueue struct {
	*redisBroker
	name string
	keys queuesupport.Keys
}

// Create implements Queue. Nothing has to be known about the queue later.
func (q *redisQueue) Create(ctx context.Context) (Attributes, error) {
	return nil, q.client.Set(ctx, q.keys.Exists, 1, 0).Err()
}

// Publish implements Queue.
func (q *redisQueue) Publish(ctx context.Context, body []byte) error {
	// The ID is made here, so that a request that is repeated doesn't add another message.
	id := strconv.FormatInt(time.Now().UnixMilli(), 10) + "-" + rand.Text()
	return queuesupport.Publish.Run(ctx, q.client, q.keys.List(), id, body).Err()
}

// PublishAndWait implements Queue. Redis has a message once it said so.
func (q *redisQueue) PublishAndWait(ctx context.Context, body []byte) error {
	return q.Publish(ctx, body)
}

// Receive implements Queue.
func (q *redisQueue) Receive(ctx context.Context, limit int, hide time.Duration, attempts int) ([]Message, error) {
	if limit < 1 || hide <= 0 {
		return nil, errors.New("queue: receiving takes a limit of at least 1 and a time to hide messages for")
	}
	for {
		changed, err := q.changed(ctx, q.keys.Wake) // before looking, so that nothing is missed
		if err != nil {
			return nil, err
		}
		msgs, next, err := q.take(ctx, min(limit, redisBatch), hide, attempts)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil || len(msgs) > 0 {
			return msgs, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-changed:
		case <-time.After(next):
		}
	}
}

// take hands out what is available. If that is nothing, next is when to look again.
func (q *redisQueue) take(ctx context.Context, limit int, hide time.Duration, attempts int) (msgs []Message, next time.Duration, err error) {
	out, err := queuesupport.Receive.Run(ctx, q.client, q.keys.List(), limit, hide.Microseconds(), attempts).Slice()
	if err != nil {
		return nil, 0, err
	}
	if len(out) == 0 {
		return nil, 0, ErrGone
	}
	unexpected := errors.New("queue: Redis gave an answer that makes no sense")
	due, ok1 := out[0].(int64)
	dropped, ok2 := out[1].(int64)
	if !ok1 || !ok2 || len(out)%3 != 2 {
		return nil, 0, unexpected
	}
	if dropped > 0 {
		log.Printf("queue: giving up on %d messages in %s after %d attempts", dropped, q.name, attempts)
	}
	for m := range slices.Chunk(out[2:], 3) {
		id, ok1 := m[0].(string)
		body, ok2 := m[1].(string)
		tries, ok3 := m[2].(int64)
		if !ok1 || !ok2 || !ok3 {
			return nil, 0, unexpected
		}
		msg := Message{ID: id, Body: []byte(body), Attempt: int(tries)}
		sent, _, _ := strings.Cut(id, "-")
		if ms, err := strconv.ParseInt(sent, 10, 64); err == nil {
			msg.Sent = time.UnixMilli(ms)
		}
		msgs = append(msgs, msg)
	}
	next = redisLook
	if due >= 0 {
		// A bit later, since it is due a moment after it could be by this clock.
		next = min(next, time.Duration(due)*time.Microsecond+time.Millisecond)
	}
	return msgs, next, nil
}

// Hide implements Queue.
func (q *redisQueue) Hide(ctx context.Context, msgs []Message, d time.Duration) error {
	return q.each(ctx, queuesupport.Hide, msgs, d.Microseconds())
}

// Done implements Queue.
func (q *redisQueue) Done(ctx context.Context, msgs []Message) error {
	return q.each(ctx, queuesupport.Done, msgs)
}

// each runs a script for messages, and goes on after a failure.
func (q *redisQueue) each(ctx context.Context, script *redis.Script, msgs []Message, first ...any) error {
	var failed []error
	for batch := range slices.Chunk(msgs, redisBatch) {
		args := slices.Clone(first)
		for _, m := range batch {
			args = append(args, m.ID, m.Attempt)
		}
		failed = append(failed, script.Run(ctx, q.client, q.keys.List(), args...).Err())
	}
	return errors.Join(failed...)
}

// Check implements Queue.
func (q *redisQueue) Check(ctx context.Context) error {
	n, err := q.client.Exists(ctx, q.keys.Exists).Result()
	if err == nil && n == 0 {
		return ErrGone
	}
	return err
}

// Stats implements Queue.
func (q *redisQueue) Stats(ctx context.Context) (Stats, error) {
	n, err := queuesupport.Stats.Run(ctx, q.client, q.keys.List()).Int64Slice()
	if err != nil {
		return Stats{}, err
	}
	return Stats{Waiting: n[0], Hidden: n[1]}, nil
}

// Delete implements Queue.
func (q *redisQueue) Delete(ctx context.Context) error {
	if err := q.client.Unlink(ctx, q.keys.Exists, q.keys.Due, q.keys.Body, q.keys.Tries).Err(); err != nil {
		return err
	}
	return q.client.Publish(ctx, q.keys.Wake, "").Err() // whoever reads it finds out
}

// Warning implements Warner.
func (q *redisQueue) Warning(ctx context.Context) (string, error) {
	info, err := q.client.InfoMap(ctx, "memory", "persistence").Result()
	if err != nil {
		return "", err
	}
	var warnings []string
	if policy := info["Memory"]["maxmemory_policy"]; policy != "" && policy != "noeviction" {
		warnings = append(warnings, fmt.Sprintf("Redis removes data when its memory is full, which can lose work. Set its maxmemory-policy to noeviction instead of %s.", policy))
	}
	if info["Persistence"]["aof_enabled"] == "0" {
		warnings = append(warnings, "Redis can lose recent work when it restarts. Set its appendonly to yes.")
	}
	return strings.Join(warnings, " "), nil
}
