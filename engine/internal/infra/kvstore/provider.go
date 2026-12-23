package kvstore

import (
	"fmt"
	"strings"
)

// Config chooses the key-value store. Each driver has its own struct.
type Config struct {
	Backend string `env:"KV_BACKEND" help:"The key-value store: badger. Defaults to badger with a standalone deployment."`

	Badger BadgerConfig
}

// driver is one kind of key-value store.
type driver struct {
	// shareable says whether several processes can use the store at once.
	shareable bool
	// check returns what is wrong with the driver's own settings.
	check func(Config) []string
	open  func(Config) (KVStore, error)
}

var drivers = map[string]driver{
	"badger": {
		shareable: false, // it locks its folder
		check:     func(c Config) []string { return c.Badger.check() },
		open:      func(c Config) (KVStore, error) { return NewBadgerStore(c.Badger) },
	},
}

// Drivers names every driver, and says whether several processes can use it at once.
func Drivers() map[string]bool {
	out := make(map[string]bool, len(drivers))
	for name, d := range drivers {
		out[name] = d.shareable
	}
	return out
}

// Driver is the name of the chosen driver, as in Drivers.
func (c Config) Driver() string { return strings.ToLower(c.Backend) }

// Check returns what is wrong with the settings of the chosen driver. The
// settings of the others don't matter.
func (c Config) Check() []string {
	if d, ok := drivers[c.Driver()]; ok {
		return d.check(c)
	}
	return nil
}

// Open opens the configured store.
func Open(c Config) (KVStore, error) {
	d, ok := drivers[c.Driver()]
	if !ok {
		return nil, fmt.Errorf("unknown kv backend: %q", c.Backend)
	}
	return d.open(c)
}
