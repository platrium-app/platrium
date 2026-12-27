// Package queuesupport has the scripts that make a queue out of Redis.
//
// Each runs as one step, so that two workers never get the same message, and tells the
// time by the clock of Redis. All keys of a queue are on one node of a Redis Cluster.
//
// During an update, engines of two versions work on the same queues. So a change here has
// to get along with the version before.
package queuesupport

import (
	_ "embed"

	"github.com/redis/go-redis/v9"
)

//go:embed publish.lua
var publish string

//go:embed receive.lua
var receive string

//go:embed hide.lua
var hide string

//go:embed done.lua
var done string

//go:embed stats.lua
var stats string

// The comment at the top of each file says what it takes and returns.
var (
	Publish = redis.NewScript(publish)
	Receive = redis.NewScript(receive)
	Hide    = redis.NewScript(hide)
	Done    = redis.NewScript(done)
	Stats   = redis.NewScript(stats)
)

// Keys are those of one queue.
type Keys struct {
	Exists string // there while the queue is
	Due    string // sorted set of message IDs, by when they may be handed out in microseconds
	Body   string // hash of message ID to text
	Tries  string // hash of message ID to how often it was handed out
	Wake   string // channel that hears when there may be something to receive
}

// KeysOf returns the keys of the queue with this name.
func KeysOf(name string) Keys {
	at := "platrium:queue:{" + name + "}:"
	return Keys{Exists: at + "exists", Due: at + "due", Body: at + "body", Tries: at + "tries", Wake: at + "wake"}
}

// List returns the keys as every script takes them.
func (k Keys) List() []string { return []string{k.Exists, k.Due, k.Body, k.Tries, k.Wake} }
