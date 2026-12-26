package kvstore

import (
	"context"
	"fmt"
	"strings"

	"platrium/internal/framework/driver"
)

// Config chooses the key-value store. Each driver has its own struct.
type Config struct {
	Backend string `env:"KV_BACKEND" help:"The key-value store: badger or dynamodb. Defaults to badger with a standalone deployment."`

	Badger   BadgerConfig
	DynamoDB DynamoDBConfig
}

var drivers = driver.Registry[Config, KVStore]{
	"badger":   func(c Config) driver.Driver[KVStore] { return badgerDriver{c.Badger} },
	"dynamodb": func(c Config) driver.Driver[KVStore] { return dynamoDriver{c.DynamoDB} },
}

// Drivers returns every driver by name.
func Drivers() map[string]driver.Kind { return drivers.Kinds() }

// Driver is the name of the chosen driver, as in Drivers.
func (c Config) Driver() string { return strings.ToLower(c.Backend) }

// Check returns what is wrong with the settings of the chosen driver.
func (c Config) Check() []string { return drivers.Check(c.Driver(), c) }

// Open opens the configured store.
func Open(ctx context.Context, c Config) (KVStore, error) {
	build, ok := drivers[c.Driver()]
	if !ok {
		return nil, fmt.Errorf("unknown kv backend: %q", c.Backend)
	}
	return build(c).Open(ctx)
}
