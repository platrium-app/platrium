// Package queue carries messages to the background worker.
//
// A message that was received is hidden from everyone else for a while. If it is
// not reported as done by then, because its worker crashed for example, it is
// handed out again. So a message may arrive twice, but is never lost.
package queue

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"platrium/internal/infra/driver"
)

// ErrDropped is returned by SendAndWait for a message that was given up on,
// because working on it failed too often.
var ErrDropped = errors.New("queue: the message was given up on")

// Message is something a Source handed out.
type Message struct {
	ID   string
	Body []byte
	// Attempt says how often the message was handed out, counting this time.
	Attempt int
}

// Source is where messages come from.
type Source interface {
	// Receive waits until there are messages and returns up to limit of them. Nobody
	// else gets them for as long as hide says. It returns early only with an error.
	Receive(ctx context.Context, limit int, hide time.Duration) ([]Message, error)
	// Hide changes how long received messages stay hidden, counted from now: longer
	// when the work takes a while, shorter to have them handed out again.
	Hide(ctx context.Context, msgs []Message, d time.Duration) error
	// Done removes messages for good.
	Done(ctx context.Context, msgs []Message) error
}

// Queue is a Source that this server writes to itself.
type Queue interface {
	Source
	// Send returns once the queue has the message.
	Send(ctx context.Context, body []byte) error
	// SendAndWait returns once a crash of this process can't lose the message any
	// more. A queue that only lives in memory therefore waits until it is done. If
	// ctx ends first, the message stays in the queue.
	SendAndWait(ctx context.Context, body []byte) error
}

// Broker has any number of queues.
type Broker interface {
	// Open returns the queue with that name.
	Open(ctx context.Context, name string) (Queue, error)
}

// Config chooses where queues are kept.
type Config struct {
	Broker string `env:"QUEUE_BACKEND" help:"Where work for the background worker waits: memory. Defaults to memory with a standalone deployment."`
}

var drivers = driver.Registry[Config, Broker]{
	"memory": func(Config) driver.Driver[Broker] { return memoryDriver{} },
}

// Drivers returns every driver by name.
func Drivers() map[string]driver.Kind { return drivers.Kinds() }

// Driver is the name of the chosen driver, as in Drivers.
func (c Config) Driver() string { return strings.ToLower(c.Broker) }

// Check returns what is wrong with the settings of the chosen driver.
func (c Config) Check() []string { return drivers.Check(c.Driver(), c) }

// Open connects to the configured queues.
func Open(ctx context.Context, c Config) (Broker, error) {
	build, ok := drivers[c.Driver()]
	if !ok {
		return nil, fmt.Errorf("unknown queue backend: %q", c.Broker)
	}
	return build(c).Open(ctx)
}
