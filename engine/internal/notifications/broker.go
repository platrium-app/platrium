package notifications

import (
	"context"
	"encoding/json"
	"log"
	"maps"
	"slices"
	"sync"
	"time"

	"platrium/internal/infra/livebus"
)

// Broker is the one door for notifications, and passes them on to whoever has to know.
type Broker struct {
	bus  livebus.Bus
	live *outbox
	push *outbox // nil if nothing is pushed

	mu sync.Mutex
	// followers has who wants to know about each drive, or StorageTopic.
	followers map[string]map[*Follower]bool
}

// pushPause is how long changes are collected before the worker is asked to push. Apps
// that are open read the feed meanwhile, so they need no push.
const pushPause = 2 * time.Second

// NewBroker returns a broker that does nothing until it is started. request asks the
// worker for a push, and is nil if this server doesn't push.
func NewBroker(bus livebus.Bus, request func(context.Context, Message) error) *Broker {
	b := &Broker{bus: bus, followers: map[string]map[*Follower]bool{}}
	b.live = newOutbox("live bus", 0, b.sendLive)
	if request != nil {
		b.push = newOutbox("worker", pushPause, func(ctx context.Context, n Notification) error {
			m, err := Pack(n)
			if err != nil {
				return err
			}
			return request(ctx, m)
		})
	}
	return b
}

// Start makes the broker send and listen until ctx ends.
func (b *Broker) Start(ctx context.Context) error {
	if err := b.bus.Listen(ctx, livebus.Listener{Hear: b.hear, Missed: b.missed}); err != nil {
		return err
	}
	go b.live.run(ctx)
	if b.push != nil {
		go b.push.run(ctx)
	}
	return nil
}

// Publish passes a notification on. It never waits and never fails, so that it can't
// slow down or undo what it is about. A notification may get lost, and if there are
// several about the same thing, only the newest may arrive.
func (b *Broker) Publish(n Notification) {
	if n.Live() {
		b.live.put(n)
	}
	if p, ok := n.(Pushable); ok {
		b.Push(p)
	}
}

// Push is Publish for apps that aren't open only.
func (b *Broker) Push(n Pushable) {
	if b.push != nil {
		b.push.put(n)
	}
}

func (b *Broker) sendLive(ctx context.Context, n Notification) error {
	m, err := Pack(n)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return b.bus.Publish(ctx, raw)
}

// hear takes what any engine published.
func (b *Broker) hear(raw []byte) {
	var m Message
	err := json.Unmarshal(raw, &m)
	if err == nil {
		var n Notification
		if n, err = m.Unpack(); err == nil {
			id, _ := n.Subject()
			b.wake(id)
			return
		}
	}
	// Another version of the engine may know more types.
	log.Printf("notifications: ignoring a live message: %v", err)
}

// missed treats everything as changed.
func (b *Broker) missed() {
	b.mu.Lock()
	drives := slices.Collect(maps.Keys(b.followers))
	b.mu.Unlock()
	for _, id := range drives {
		b.wake(id)
	}
}

func (b *Broker) wake(driveID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for f := range b.followers[driveID] {
		f.changed(driveID)
	}
}

// Follow returns a Follower of some drives, or of StorageTopic, which has to be stopped in the end. It
// doesn't check who is asking.
func (b *Broker) Follow(driveIDs []string) *Follower {
	f := &Follower{broker: b, drives: driveIDs, waiting: map[string]bool{}, wake: make(chan struct{}, 1)}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, id := range driveIDs {
		if b.followers[id] == nil {
			b.followers[id] = map[*Follower]bool{}
		}
		b.followers[id][f] = true
	}
	return f
}

// Follower collects which of its drives changed until somebody asks. However many
// changes there are, it never holds more than one entry for each drive.
type Follower struct {
	broker *Broker
	drives []string
	wake   chan struct{}

	mu      sync.Mutex
	waiting map[string]bool
}

// Changed receives when there is something to Take.
func (f *Follower) Changed() <-chan struct{} { return f.wake }

// Take returns the drives that changed since the last call.
func (f *Follower) Take() map[string]bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	taken := f.waiting
	f.waiting = map[string]bool{}
	return taken
}

// Stop ends the following.
func (f *Follower) Stop() {
	f.broker.mu.Lock()
	defer f.broker.mu.Unlock()
	for _, id := range f.drives {
		delete(f.broker.followers[id], f)
		if len(f.broker.followers[id]) == 0 {
			delete(f.broker.followers, id)
		}
	}
}

func (f *Follower) changed(driveID string) {
	f.mu.Lock()
	f.waiting[driveID] = true
	f.mu.Unlock()
	signal(f.wake)
}

// signal makes a channel with room for one ready to receive from.
func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
