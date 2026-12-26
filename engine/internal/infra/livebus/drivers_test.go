package livebus_test

import (
	"context"
	"crypto/rand"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"platrium/internal/connectors/redis"
	"platrium/internal/connectors/redis/redistest"
	"platrium/internal/infra/livebus"
	"platrium/internal/infra/livebus/livebustest"
)

// buses opens every driver for livebustest.
var buses = map[string]func(t *testing.T) (a, b livebus.Bus){
	"memory": func(*testing.T) (livebus.Bus, livebus.Bus) {
		m := livebus.NewMemory()
		return m, m
	},
	livebus.Redis: func(t *testing.T) (livebus.Bus, livebus.Bus) {
		name := rand.Text()
		return openRedis(t, name), openRedis(t, name)
	},
}

func openRedis(t *testing.T, installation string) livebus.Bus {
	t.Helper()
	b, err := livebus.Open(t.Context(), livebus.Config{Bus: livebus.Redis, RedisURL: redistest.URL(t)}, installation)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// What is said while the connection is gone is lost, so whoever listens has to know.
func TestRedisLostConnection(t *testing.T) {
	name := rand.Text()
	b, other := openRedis(t, name), openRedis(t, rand.Text())
	heard, missed := make(chan string, 10), make(chan struct{}, 10)
	l := livebus.Listener{Hear: func(msg []byte) { heard <- string(msg) }, Missed: func() { missed <- struct{}{} }}
	if err := b.Listen(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	client, err := redisconn.Open(t.Context(), redistest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	kill := func(ctx context.Context, c *redis.Client) error {
		return c.ClientKillByFilter(ctx, "TYPE", "pubsub").Err()
	}
	if c, ok := client.(*redis.ClusterClient); ok {
		err = c.ForEachMaster(t.Context(), kill)
	} else {
		err = kill(t.Context(), client.(*redis.Client))
	}
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-missed:
	case <-time.After(20 * time.Second):
		t.Fatal("it wasn't told that it missed something")
	}
	for _, bus := range []livebus.Bus{other, b} { // the first is of another installation
		if err := bus.Publish(t.Context(), []byte("a")); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-heard:
	case <-time.After(20 * time.Second):
		t.Fatal("it doesn't hear anything any more")
	}
	select {
	case msg := <-heard:
		t.Errorf("it heard %q of another installation", msg)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestDrivers(t *testing.T) {
	for name := range livebus.Drivers() {
		open := buses[name]
		if open == nil {
			t.Errorf("the driver %s isn't tested: add it to buses", name)
			continue
		}
		t.Run(name, func(t *testing.T) { livebustest.Run(t, open) })
	}
}
