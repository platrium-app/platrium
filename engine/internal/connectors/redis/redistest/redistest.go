// Package redistest finds the Redis that tests use.
package redistest

import (
	"context"
	"os"
	"testing"

	"platrium/internal/connectors/redis"
)

// URL returns the address in PLATRIUM_TEST_REDIS_URL, and skips the test if there is none.
// What the test writes there needs a name of its own, since nothing is removed.
func URL(t *testing.T) string {
	t.Helper()
	address := os.Getenv("PLATRIUM_TEST_REDIS_URL")
	if address == "" {
		t.Skip("PLATRIUM_TEST_REDIS_URL is not set")
	}
	if _, err := redisconn.Open(context.Background(), address); err != nil {
		t.Fatal(err)
	}
	return address
}
