// Package livebus tells every engine something at once.
//
// It isn't a queue. Everybody who listens hears every message, nobody confirms one,
// and one may get lost. So it only carries hints that something is worth a look.
package livebus

import (
	"context"
	"fmt"
	"strings"

	"platrium/internal/framework/driver"
)

// Redis is the name of the driver for Redis and Valkey.
const Redis = "redis"

// MaxMessage is how many bytes a message may have, whatever the driver allows.
const MaxMessage = 8 << 10

// Bus is what a driver opens. livebustest checks what is said here.
type Bus interface {
	// Publish sends a message to every listener, those of this process too. It is no
	// error if there are none.
	Publish(ctx context.Context, msg []byte) error
	// Listen returns once messages are heard, and goes on until ctx ends. A driver that
	// loses its connection has to restore it by itself.
	Listen(ctx context.Context, l Listener) error
}

// Listener is told what comes in. It is called for one message at a time and has to
// return quickly, without publishing.
type Listener struct {
	Hear func(msg []byte)
	// Missed is called if messages may have been lost, such as after the connection was.
	Missed func()
}

// Config chooses how the engines of an installation tell each other something.
type Config struct {
	Bus string `env:"LIVE_BUS" help:"How engines tell each other what just changed: memory or redis (Redis or Valkey). Defaults to memory with a standalone deployment."`

	RedisURL string `env:"LIVE_BUS_REDIS_URL" help:"With LIVE_BUS=redis: another Redis for this than the one in REDIS_URL. It doesn't have to save anything."`

	installation string
}

var drivers = driver.Registry[Config, Bus]{
	"memory": func(Config) driver.Driver[Bus] { return memoryDriver{} },
	Redis: func(c Config) driver.Driver[Bus] {
		return redisDriver{url: c.RedisURL, channel: "platrium:" + c.installation + ":live"}
	},
}

// Drivers returns every driver by name.
func Drivers() map[string]driver.Kind { return drivers.Kinds() }

// Driver is the name of the chosen driver, as in Drivers.
func (c Config) Driver() string { return strings.ToLower(c.Bus) }

// Check returns what is wrong with the settings of the chosen driver.
func (c Config) Check() []string { return drivers.Check(c.Driver(), c) }

// Open opens the chosen driver. Only engines of the same installation hear each other.
func Open(ctx context.Context, c Config, installation string) (Bus, error) {
	c.installation = installation
	build, ok := drivers[c.Driver()]
	if !ok {
		return nil, fmt.Errorf("unknown live bus: %q", c.Bus)
	}
	return build(c).Open(ctx)
}
