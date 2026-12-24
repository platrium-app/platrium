package notifications

import (
	"context"
	"log"
	"sync"
	"time"
)

// sendTimeout is how long one notification may take to be handed over.
const sendTimeout = 10 * time.Second

// outbox hands notifications over to something that may be slow or broken, one after
// the other. While one is on its way, those behind it that are about the same thing
// become one, so a burst stays small.
type outbox struct {
	to string
	// pause is how long it collects before it sends.
	pause time.Duration
	send  func(context.Context, Notification) error
	wake  chan struct{}

	mu      sync.Mutex
	waiting map[subject]Notification
}

type subject struct {
	kind Type
	id   string
}

func newOutbox(to string, pause time.Duration, send func(context.Context, Notification) error) *outbox {
	return &outbox{to: to, pause: pause, send: send, wake: make(chan struct{}, 1), waiting: map[subject]Notification{}}
}

func (o *outbox) put(n Notification) {
	id, version := n.Subject()
	key := subject{n.Type(), id}
	o.mu.Lock()
	defer o.mu.Unlock()
	// Two changes that were saved in one order may be reported in the other.
	if have := o.waiting[key]; have != nil {
		if _, newest := have.Subject(); newest > version {
			return
		}
	}
	o.waiting[key] = n
	signal(o.wake)
}

func (o *outbox) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-o.wake:
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(o.pause):
		}
		o.mu.Lock()
		batch := o.waiting
		o.waiting = map[subject]Notification{}
		o.mu.Unlock()
		for key, n := range batch {
			sending, cancel := context.WithTimeout(ctx, sendTimeout)
			err := o.send(sending, n)
			cancel()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				// Whoever should have got it catches up with the next one.
				log.Printf("notifications: failed to pass %s for %s to the %s: %v", key.kind, key.id, o.to, err)
			}
		}
	}
}
