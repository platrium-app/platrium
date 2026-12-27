// Package ratelimit bounds how often somebody may do something, so that passwords and
// codes can't be guessed by trying.
package ratelimit

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/httprate"
	"github.com/redis/go-redis/v9"

	"platrium/internal/clientaddr"
)

// Limiter counts requests: in Redis, for all engines together, or in this process.
type Limiter struct {
	client redis.UniversalClient
	prefix string
	from   *clientaddr.Finder
}

// New returns the limiter of an installation. client is nil without Redis.
func New(from *clientaddr.Finder, client redis.UniversalClient, installation string) *Limiter {
	return &Limiter{client: client, prefix: "platrium:" + installation + ":limit:", from: from}
}

// ByIP lets each address through so many times in a period. Limits with another name
// count apart.
func (l *Limiter) ByIP(name string, requests int, period time.Duration) func(http.Handler) http.Handler {
	if l.client == nil {
		return httprate.LimitBy(requests, period, l.key)
	}
	return httprate.Limit(requests, period, httprate.WithKeyFuncs(l.key),
		httprate.WithLimitCounter(&counter{Limiter: l, name: name, period: period}),
		httprate.WithErrorHandler(func(w http.ResponseWriter, _ *http.Request, err error) {
			log.Printf("ratelimit: could not count a request: %v", err)
			http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
		}))
}

// key is what requests are counted by. Of an IPv6 address it is the network, since one
// person has all of it.
func (l *Limiter) key(r *http.Request) (string, error) {
	return httprate.CanonicalizeIP(l.from.Of(r).String()), nil
}

// counter is an httprate.LimitCounter in Redis, with one number for each key and period.
type counter struct {
	*Limiter
	name   string
	period time.Duration
}

// patience is short, since the limiter handles one request at a time.
const patience = time.Second

func (c *counter) Config(int, time.Duration) {}

func (c *counter) key(key string, window time.Time) string {
	// Both periods that are read together are on the same node of a Redis Cluster.
	return c.prefix + c.name + ":{" + key + "}:" + strconv.FormatInt(window.Unix(), 10)
}

func (c *counter) Increment(key string, window time.Time) error { return c.IncrementBy(key, window, 1) }

func (c *counter) IncrementBy(key string, window time.Time, amount int) error {
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	_, err := c.client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		k := c.key(key, window)
		p.IncrBy(ctx, k, int64(amount))
		p.Expire(ctx, k, 3*c.period) // the next one still looks at it
		return nil
	})
	return err
}

func (c *counter) Get(key string, window, before time.Time) (now, earlier int, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	values, err := c.client.MGet(ctx, c.key(key, window), c.key(key, before)).Result()
	if err != nil {
		return 0, 0, err
	}
	if len(values) != 2 {
		return 0, 0, errors.New("Redis gave an answer that makes no sense")
	}
	number := func(v any) int {
		s, _ := v.(string) // nil if nobody counted
		n, _ := strconv.Atoi(s)
		return n
	}
	return number(values[0]), number(values[1]), nil
}
