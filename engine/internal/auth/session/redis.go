package session

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisStore keeps web sessions in Redis, so that every engine knows them and a restart
// doesn't end them. The one that scs has can't be used with Redis Cluster.
type RedisStore struct {
	client redis.UniversalClient
	prefix string
}

// NewRedisStore returns the sessions of an installation.
func NewRedisStore(client redis.UniversalClient, installation string) *RedisStore {
	return &RedisStore{client: client, prefix: "platrium:" + installation + ":session:"}
}

// FindCtx implements scs.CtxStore.
func (s *RedisStore) FindCtx(ctx context.Context, token string) ([]byte, bool, error) {
	b, err := s.client.Get(ctx, s.prefix+token).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, false, nil
	}
	return b, err == nil, err
}

// CommitCtx implements scs.CtxStore.
func (s *RedisStore) CommitCtx(ctx context.Context, token string, b []byte, expiry time.Time) error {
	return s.client.SetArgs(ctx, s.prefix+token, b, redis.SetArgs{ExpireAt: expiry}).Err()
}

// DeleteCtx implements scs.CtxStore.
func (s *RedisStore) DeleteCtx(ctx context.Context, token string) error {
	return s.client.Del(ctx, s.prefix+token).Err()
}

// Find implements scs.Store.
func (s *RedisStore) Find(token string) ([]byte, bool, error) {
	return s.FindCtx(context.Background(), token)
}

// Commit implements scs.Store.
func (s *RedisStore) Commit(token string, b []byte, expiry time.Time) error {
	return s.CommitCtx(context.Background(), token, b, expiry)
}

// Delete implements scs.Store.
func (s *RedisStore) Delete(token string) error { return s.DeleteCtx(context.Background(), token) }
