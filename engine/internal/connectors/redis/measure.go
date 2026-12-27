package redisconn

import (
	"context"
	"errors"
	"net"

	"github.com/redis/go-redis/v9"

	"platrium/internal/infra/telemetry"
)

// measured reports how long Redis takes.
type measured struct{}

func (measured) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) { return next(ctx, network, addr) }
}

func (measured) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		return measure(ctx, cmd.Name(), func(ctx context.Context) error { return next(ctx, cmd) })
	}
}

func (measured) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		return measure(ctx, "pipeline", func(ctx context.Context) error { return next(ctx, cmds) })
	}
}

func measure(ctx context.Context, operation string, do func(context.Context) error) error {
	return telemetry.Store(ctx, "redis", operation, func(ctx context.Context) (string, error) {
		err := do(ctx)
		if errors.Is(err, redis.Nil) || redis.HasErrorPrefix(err, "NOSCRIPT") { // it isn't there, or not yet
			return "ok", err
		}
		return telemetry.Outcome(err), err
	})
}
