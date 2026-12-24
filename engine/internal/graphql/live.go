package graphql

import (
	"context"
	"fmt"
	"slices"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/notifications"
)

const (
	// maxFollowed is how many roots one subscription may follow.
	maxFollowed = 1000
	// liveInterval is the shortest time between two messages of a subscription. What
	// happens in between comes together in the next one.
	liveInterval = time.Second
	// liveCheckBatch bounds one permission check.
	liveCheckBatch = 200
)

// followRoots sends which of some roots changed until ctx ends, or the user may not
// listen any more.
//
// A connection stays open for hours, so nothing is taken from when it was opened:
// before every message, the user has to be signed in still, and each root is checked
// again.
func (r *Resolver) followRoots(ctx context.Context, rootIDs []string) (<-chan []string, error) {
	if len(rootIDs) == 0 || len(rootIDs) > maxFollowed {
		return nil, fmt.Errorf("%w: follow 1 to %d roots", apperr.ErrInvalid, maxFollowed)
	}
	first := slices.Compact(slices.Sorted(slices.Values(rootIDs)))
	drives, err := r.followable(ctx, first)
	if err != nil {
		return nil, err
	}
	// From here on nothing is missed, and what changed before is in the first message.
	follower := r.follow(drives)
	out := make(chan []string, 1)
	out <- first
	go func() {
		defer close(out)
		defer follower.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(liveInterval):
			}
			select {
			case <-ctx.Done():
				return
			case <-follower.Changed():
			}
			var changed []string
			for id := range follower.Take() {
				for root, in := range drives {
					if in == id {
						changed = append(changed, root)
					}
				}
			}
			if len(changed) == 0 {
				continue
			}
			slices.Sort(changed)
			still, err := r.followable(ctx, changed)
			if err != nil {
				return // signed out, or no way to tell
			}
			select {
			case <-ctx.Done():
				return
			case out <- changed:
			}
			for _, root := range changed {
				if _, ok := still[root]; !ok {
					delete(drives, root)
				}
			}
		}
	}()
	return out, nil
}

// followable returns the drive of each root that the user can open now.
func (r *Resolver) followable(ctx context.Context, rootIDs []string) (map[string]string, error) {
	if err := r.SignedIn(ctx); err != nil {
		return nil, err
	}
	p, err := r.Actors.Principal(ctx)
	if err != nil {
		return nil, err
	}
	drives := map[string]string{}
	for chunk := range slices.Chunk(rootIDs, liveCheckBatch) {
		items, err := r.FSOps.GetItems(ctx, p, chunk)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			drives[it.ID] = it.DriveID
		}
	}
	return drives, nil
}

func (r *Resolver) follow(drives map[string]string) *notifications.Follower {
	var ids []string
	for _, id := range drives {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return r.Broker.Follow(slices.Compact(ids))
}
