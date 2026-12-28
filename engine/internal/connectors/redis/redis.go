// Package redisconn connects to Redis, or to Valkey, which is the same for us.
package redisconn

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Config is how to reach the Redis of an installation.
type Config struct {
	URL string `env:"REDIS_URL" help:"The Redis or Valkey that the processes of an installation share, such as rediss://user:password@redis.platrium.org:6379/0. With it, web sign-ins survive a restart. Required for a cluster. For Redis Cluster, add another node with ?addr=host:port, and for Sentinel, ?master_name=name."`
}

// Check returns what is wrong with a URL, which is the value of a setting.
func Check(setting, address string) []string {
	if address == "" {
		return []string{setting + " is not set."}
	}
	if _, err := build(address); err != nil {
		return []string{fmt.Sprintf("%s can't be used: %v.", setting, err)}
	}
	return nil
}

var (
	mu      sync.Mutex
	clients = map[string]redis.UniversalClient{}
)

// Open returns the client for a URL. Everybody in this process who asks for the same one
// shares its connections, so nobody may close it.
func Open(ctx context.Context, address string) (redis.UniversalClient, error) {
	mu.Lock()
	client := clients[address]
	if client == nil {
		var err error
		if client, err = build(address); err != nil {
			mu.Unlock()
			return nil, err
		}
		client.AddHook(measured{})
		clients[address] = client
	}
	mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("failed to reach Redis: %w", err)
	}
	return client, nil
}

// build contacts nothing.
func build(address string) (redis.UniversalClient, error) {
	u, err := url.Parse(address)
	switch {
	case err != nil: // which would repeat the password
		return nil, errors.New("it isn't a valid URL")
	case u.Scheme != "redis" && u.Scheme != "rediss" || u.Host == "":
		return nil, errors.New("it has to look like redis://host:6379, or rediss:// for an encrypted connection")
	}
	switch q := u.Query(); {
	case q.Has("master_name"):
		o, err := redis.ParseFailoverURL(address)
		if err != nil {
			return nil, err
		}
		return redis.NewFailoverClient(o), nil
	case q.Has("addr"):
		o, err := redis.ParseClusterURL(address)
		if err != nil {
			return nil, err
		}
		return redis.NewClusterClient(o), nil
	}
	o, err := redis.ParseURL(address)
	if err != nil {
		return nil, err
	}
	return redis.NewClient(o), nil
}
