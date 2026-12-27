package queue

import (
	"bytes"
	"container/heap"
	"context"
	"errors"
	"log"
	"strconv"
	"sync"
	"time"
)

// memoryDriver keeps queues in this process.
type memoryDriver struct{}

// Shareable is false: no other process can see them.
func (memoryDriver) Shareable() bool { return false }

func (memoryDriver) Check() []string { return nil }

func (memoryDriver) Open(context.Context) (Broker, error) { return NewMemory(), nil }

// Memory is a Broker whose queues live in this process, and end with it.
type Memory struct {
	mu     sync.Mutex
	queues map[string]*memoryQueue
}

// NewMemory returns a Memory without any queues.
func NewMemory() *Memory { return &Memory{queues: map[string]*memoryQueue{}} }

// Queue implements Broker. A queue is made by its first use.
func (m *Memory) Queue(name string) Queue {
	m.mu.Lock()
	defer m.mu.Unlock()
	q := m.queues[name]
	if q == nil {
		q = &memoryQueue{name: name, byID: map[string]*memoryItem{}, changed: make(chan struct{})}
		m.queues[name] = q
	}
	return q
}

// External implements Broker.
func (m *Memory) External(Attributes) (Queue, error) {
	return nil, errors.New("a queue in memory can't belong to somebody else")
}

type memoryQueue struct {
	name string

	mu    sync.Mutex
	order memoryItems // by when they may be handed out
	byID  map[string]*memoryItem
	sent  uint64
	// changed is closed, and replaced, when a message may have become available.
	changed chan struct{}
}

type memoryItem struct {
	id       string
	seq      uint64
	body     []byte
	attempts int
	from     time.Time // hidden until then
	at       int       // its place in the heap
	sent     time.Time
	ended    chan error
}

func (q *memoryQueue) Create(context.Context) (Attributes, error) { return nil, nil }

func (q *memoryQueue) Publish(_ context.Context, body []byte) error {
	q.push(body)
	return nil
}

func (q *memoryQueue) PublishAndWait(ctx context.Context, body []byte) error {
	item := q.push(body)
	select {
	case err := <-item.ended:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (q *memoryQueue) push(body []byte) *memoryItem {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.sent++
	item := &memoryItem{
		id: strconv.FormatUint(q.sent, 10), seq: q.sent, body: bytes.Clone(body),
		from: time.Now(), ended: make(chan error, 1),
	}
	item.sent = item.from
	heap.Push(&q.order, item)
	q.byID[item.id] = item
	q.wake()
	return item
}

func (q *memoryQueue) Receive(ctx context.Context, limit int, hide time.Duration, attempts int) ([]Message, error) {
	if limit < 1 || hide <= 0 {
		return nil, errors.New("queue: receiving takes a limit of at least 1 and a time to hide messages for")
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		msgs, next, changed := q.take(limit, hide, attempts)
		if len(msgs) > 0 {
			return msgs, nil
		}
		var due <-chan time.Time
		if next > 0 {
			due = time.After(next)
		}
		select {
		case <-ctx.Done():
		case <-changed:
		case <-due:
		}
	}
}

// take hands out what is available. If that is nothing, it returns how long until
// something is, or 0 if the queue is empty, and what is closed if that changes.
func (q *memoryQueue) take(limit int, hide time.Duration, attempts int) (msgs []Message, next time.Duration, changed <-chan struct{}) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := time.Now()
	for len(q.order) > 0 && len(msgs) < limit {
		item := q.order[0]
		if wait := item.from.Sub(now); wait > 0 {
			return msgs, wait, q.changed
		}
		if attempts > 0 && item.attempts >= attempts {
			log.Printf("queue %s: giving up on message %s after %d attempts", q.name, item.id, attempts)
			q.end(item, ErrDropped)
			continue
		}
		item.attempts++
		item.from = now.Add(hide)
		heap.Fix(&q.order, item.at)
		msgs = append(msgs, Message{ID: item.id, Body: bytes.Clone(item.body), Attempt: item.attempts, Sent: item.sent})
	}
	return msgs, 0, q.changed
}

func (q *memoryQueue) Hide(_ context.Context, msgs []Message, d time.Duration) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	from := time.Now().Add(d)
	for _, m := range msgs {
		if item := q.byID[m.ID]; item != nil {
			item.from = from
			heap.Fix(&q.order, item.at)
		}
	}
	q.wake()
	return nil
}

func (q *memoryQueue) Done(_ context.Context, msgs []Message) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, m := range msgs {
		if item := q.byID[m.ID]; item != nil {
			q.end(item, nil)
		}
	}
	return nil
}

func (q *memoryQueue) Check(context.Context) error { return nil }

// Stats implements Queue.
func (q *memoryQueue) Stats(context.Context) (Stats, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	var s Stats
	now := time.Now()
	for _, item := range q.order {
		if item.from.After(now) {
			s.Hidden++
		} else {
			s.Waiting++
		}
	}
	return s, nil
}

func (q *memoryQueue) Delete(context.Context) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.order) > 0 {
		q.end(q.order[0], ErrDropped)
	}
	return nil
}

// end removes a message and tells whoever waits for it.
func (q *memoryQueue) end(item *memoryItem, err error) {
	heap.Remove(&q.order, item.at)
	delete(q.byID, item.id)
	item.ended <- err
}

func (q *memoryQueue) wake() {
	close(q.changed)
	q.changed = make(chan struct{})
}

// memoryItems is a heap of messages, with the one to hand out next on top.
type memoryItems []*memoryItem

func (s memoryItems) Len() int { return len(s) }

func (s memoryItems) Less(i, j int) bool {
	if !s[i].from.Equal(s[j].from) {
		return s[i].from.Before(s[j].from)
	}
	return s[i].seq < s[j].seq
}

func (s memoryItems) Swap(i, j int) {
	s[i], s[j] = s[j], s[i]
	s[i].at, s[j].at = i, j
}

func (s *memoryItems) Push(x any) {
	item := x.(*memoryItem)
	item.at = len(*s)
	*s = append(*s, item)
}

func (s *memoryItems) Pop() any {
	old := *s
	item := old[len(old)-1]
	old[len(old)-1] = nil
	*s = old[:len(old)-1]
	return item
}
