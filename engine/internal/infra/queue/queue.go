// Package queue carries messages to the background worker.
//
// A message that was received is hidden from everyone else for a while. If it is
// not reported as done by then, because its worker crashed for example, it is
// handed out again. So a message may arrive twice, but is never lost.
package queue

import (
	"context"
	"errors"
	"strings"
	"time"

	"platrium/internal/connectors/awscloud"
	"platrium/internal/framework/driver"
	"platrium/internal/framework/form"
)

// MaxBody is how many bytes a message may have, whatever the driver allows. What
// works with one driver therefore works with all.
const MaxBody = 256 << 10

// ErrDropped is returned by PublishAndWait for a message that was given up on,
// because working on it failed too often.
var ErrDropped = errors.New("queue: the message was given up on")

// ErrGone is returned by Receive for a queue of ours that somebody deleted. Opening it
// again makes it again.
var ErrGone = errors.New("queue: somebody deleted the queue")

// MaxAttempts is how often a message is usually handed out before it is given up on.
const MaxAttempts = 20

// Message is something a Queue handed out.
type Message struct {
	ID   string
	Body []byte
	// Attempt says how often the message was handed out, counting this time.
	Attempt int
	// Sent is when the message was published, or zero if nobody knows.
	Sent time.Time

	receipt string // what SQS wants to have back
}

// Broker has any number of queues. It is what a driver opens.
//
// Only the Controller and the worker use one. Everybody else goes through the
// Controller, so that nobody can publish to a queue that doesn't exist.
type Broker interface {
	// Queue returns a queue of ours and contacts nothing. The Controller makes up the
	// name, of up to 80 letters, digits, dashes and underscores.
	Queue(name string) Queue
	// External returns a queue that somebody else made, and contacts nothing. The
	// driver says which attributes it needs, and refuses it if one is missing, wrong or
	// unknown. A driver whose queues nobody else can reach always refuses.
	External(a Attributes) (Queue, error)
}

// Attributes is what a driver has to know about one queue, such as its URL and its
// region. Administrators see them, so keys are apart from them, in Registration.Keys.
type Attributes map[string]string

// Keyed is a driver whose queues can be somewhere else than its settings say, each with
// keys of its own. It is comparable: one that is equal has the same connection.
type Keyed interface {
	driver.Driver[Broker]
	// KeyFields says how to ask for keys.
	KeyFields() []form.Field
	// For returns the driver for a queue with these attributes. Without keys it uses those
	// in the settings.
	For(a Attributes, keys map[string]string) driver.Driver[Broker]
}

// Queue is one queue of a Broker. queuetest checks what is said here.
type Queue interface {
	// Create makes a queue of ours, and returns once it can be used. It is fine if the
	// queue exists, and if several processes do this at once. What it returns is
	// registered with the queue, and is the same each time.
	Create(ctx context.Context) (Attributes, error)
	// Publish returns once the queue has the message, which is text of at most MaxBody
	// bytes. Messages may arrive in another order.
	Publish(ctx context.Context, body []byte) error
	// PublishAndWait returns once a crash of this process can't lose the message any
	// more. A queue that only lives in memory therefore waits until it is done. If
	// ctx ends first, the message stays in the queue.
	PublishAndWait(ctx context.Context, body []byte) error
	// Receive waits until there are messages and returns up to limit of them. Nobody
	// else gets them for as long as hide says. One that was handed out so many times is
	// given up on, or never with 0. It returns early only with an error.
	Receive(ctx context.Context, limit int, hide time.Duration, attempts int) ([]Message, error)
	// Hide changes how long received messages stay hidden, counted from now: longer
	// when the work takes a while, shorter to have them handed out again.
	Hide(ctx context.Context, msgs []Message, d time.Duration) error
	// Done removes messages for good.
	Done(ctx context.Context, msgs []Message) error
	// Check returns why the queue can't be used right now.
	Check(ctx context.Context) error
	// Stats counts the messages. What somebody else changed within the last minute may be
	// missing. A queue that is gone has none.
	Stats(ctx context.Context) (Stats, error)
	// Delete removes a queue of ours with everything in it. It is fine if there is none.
	Delete(ctx context.Context) error
}

// Stats is how much there is in a queue.
type Stats struct {
	// Waiting is how many messages can be received now.
	Waiting int64
	// Hidden is how many somebody works on, or wait to be tried again.
	Hidden int64
}

// Empty says whether there are no messages at all.
func (s Stats) Empty() bool { return s == Stats{} }

// Warner is a Queue that works, but whose product may be set up in a way that loses work.
type Warner interface {
	// Warning says what to change, or nothing.
	Warning(ctx context.Context) (string, error)
}

// Config chooses where the queues of this server are kept.
type Config struct {
	Broker string `env:"QUEUE_BACKEND" help:"Where work for the background worker waits: memory, redis (Redis or Valkey, see REDIS_URL) or sqs (Amazon SQS). Defaults to memory with a standalone deployment."`

	SQSRegion    string `env:"QUEUE_SQS_REGION" help:"With QUEUE_BACKEND=sqs: the AWS region of the queues, such as eu-central-1."`
	SQSAccessKey string `env:"QUEUE_SQS_ACCESS_KEY" help:"With QUEUE_BACKEND=sqs: the access key ID. Leave both keys out to use the AWS role of this server."`
	SQSSecretKey string `env:"QUEUE_SQS_SECRET_KEY" help:"With QUEUE_BACKEND=sqs: the secret access key."`

	RedisURL string // from REDIS_URL, which isn't only for queues
}

var drivers = driver.Registry[Config, Broker]{
	"memory": func(Config) driver.Driver[Broker] { return memoryDriver{} },
	Redis:    func(c Config) driver.Driver[Broker] { return redisDriver{url: c.RedisURL} },
	SQS: func(c Config) driver.Driver[Broker] {
		return SQSDriver{Account: awscloud.Account{Region: c.SQSRegion, Keys: awscloud.Keys{ID: c.SQSAccessKey, Secret: c.SQSSecretKey}}}
	},
}

// Drivers returns every driver by name.
func Drivers() map[string]driver.Kind { return drivers.Kinds() }

// Driver is the name of the chosen driver, as in Drivers.
func (c Config) Driver() string { return strings.ToLower(c.Broker) }

// Check returns what is wrong with the settings of the chosen driver.
func (c Config) Check() []string { return drivers.Check(c.Driver(), c) }

// Backends returns every driver with its settings, for a Controller. clustered says
// that several processes share the queues.
func (c Config) Backends(clustered bool) Backends {
	b := Backends{Own: c.Driver(), Clustered: clustered, Drivers: map[string]driver.Driver[Broker]{}}
	for name, build := range drivers {
		b.Drivers[name] = build(c)
	}
	return b
}
