package graphql

import (
	"context"
	"time"

	"platrium/internal/authz"
)

// followPause collects changes that follow each other quickly.
const followPause = 100 * time.Millisecond

// Follow says right away and after every change of a topic that there may be something new,
// until ctx ends or the user doesn't have the permission any more.
func (r *Resolver) Follow(ctx context.Context, topic string, need authz.Permission) <-chan bool {
	follower := r.Broker.Follow([]string{topic})
	out := make(chan bool, 1)
	out <- true
	go func() {
		defer close(out)
		defer follower.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-follower.Changed():
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(followPause):
			}
			if err := r.stillHas(ctx, need); err != nil {
				return // signed out, or no administrator any more
			}
			select {
			case <-ctx.Done():
				return
			case out <- true:
			}
		}
	}()
	return out
}

// stillHas checks a connection that has been open for a while.
func (r *Resolver) stillHas(ctx context.Context, need authz.Permission) error {
	if err := r.SignedIn(ctx); err != nil {
		return err
	}
	_, err := r.Requires(ctx, nil, func(context.Context) (any, error) { return nil, nil }, need)
	return err
}
