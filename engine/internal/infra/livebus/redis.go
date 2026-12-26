package livebus

import (
	"context"
	"fmt"

	"github.com/redis/go-redis/v9"

	"platrium/internal/connectors/redis"
)

// redisDriver sends messages through a channel in Redis, which keeps nothing.
type redisDriver struct{ url string }

func (redisDriver) Shareable() bool { return true }

func (d redisDriver) Check() []string { return redisconn.Check("REDIS_URL", d.url) }

func (d redisDriver) Open(ctx context.Context) (Bus, error) {
	client, err := redisconn.Open(ctx, d.url)
	if err != nil {
		return nil, err
	}
	return &redisBus{client: client, channel: "platrium:live"}, nil
}

type redisBus struct {
	client  redis.UniversalClient
	channel string
}

func (b *redisBus) within(installation string) { b.channel = "platrium:" + installation + ":live" }

// Publish implements Bus.
func (b *redisBus) Publish(ctx context.Context, msg []byte) error {
	if len(msg) > MaxMessage {
		return fmt.Errorf("a live message has %d bytes, and may have %d", len(msg), MaxMessage)
	}
	return b.client.Publish(ctx, b.channel, msg).Err()
}

// Listen implements Bus.
func (b *redisBus) Listen(ctx context.Context, l Listener) error {
	heard := b.client.Subscribe(ctx, b.channel)
	if _, err := heard.Receive(ctx); err != nil { // that it is subscribed
		heard.Close()
		return fmt.Errorf("failed to listen to Redis: %w", err)
	}
	context.AfterFunc(ctx, func() { heard.Close() })
	// It restores the connection by itself, and says so. If we are too slow, it drops
	// messages without a word, which a large buffer makes unlikely.
	events := heard.ChannelWithSubscriptions(redis.WithChannelSize(10_000))
	go func() {
		for event := range events {
			if ctx.Err() != nil {
				return
			}
			switch e := event.(type) {
			case *redis.Message:
				l.Hear([]byte(e.Payload))
			case *redis.Subscription:
				l.Missed()
			}
		}
	}()
	return nil
}
