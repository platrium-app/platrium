// Package dbtest provides isolated databases for tests in other packages.
//
// By default each call gets a private in-memory SQLite database. Set
// TEST_DB_DRIVER and TEST_DB_DSN to run against a real Postgres, MySQL or
// MariaDB instead; tables are wiped before each test.
package dbtest

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"entgo.io/ent/dialect"

	"platrium/internal/infra/db"
)

// tables lists every table, used to wipe a shared real database between tests.
var tables = []string{"queues", "scheduled_jobs", "cluster", "purged_versions", "deleted_items", "file_versions", "drive_items", "drives", "auth_tokens", "drive_followers", "devicepush_targets", "devices", "domains", "grants", "group_members", "group_closures", "policy_groups", "groups", "local_credentials", "users", "idp_oidc_configs", "idp_providers", "tenants"}

// Counter counts the SQL statements a database runs.
type Counter struct{ n atomic.Int64 }

// Statements is how many statements have run since the counter was made or reset.
func (c *Counter) Statements() int { return int(c.n.Load()) }

// Reset starts counting again from zero.
func (c *Counter) Reset() { c.n.Store(0) }

// NewCounting is New with a Counter on every statement, including those run
// inside transactions. It is how a test asserts that the work for a request
// does not grow with the number of items in it.
func NewCounting(t testing.TB) (*db.DB, *Counter) {
	t.Helper()
	c := &Counter{}
	d := open(t, db.WithDriverWrapper(func(drv dialect.Driver) dialect.Driver {
		return dialect.DebugWithContext(drv, func(_ context.Context, args ...any) {
			for _, a := range args {
				if s, ok := a.(string); ok && strings.Contains(s, "query=") {
					c.n.Add(1)
				}
			}
		})
	}))
	return d, c
}

// New opens a migrated, empty database that is closed when the test ends.
func New(t testing.TB) *db.DB {
	t.Helper()
	return open(t)
}

func open(t testing.TB, opts ...db.Option) *db.DB {
	t.Helper()

	cfg := db.Config{Driver: "sqlite", AutoMigrate: true,
		DSN: fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()))}
	if drv := os.Getenv("TEST_DB_DRIVER"); drv != "" {
		cfg = db.Config{Driver: drv, DSN: os.Getenv("TEST_DB_DSN"), MaxOpenConns: 10, MaxIdleConns: 2, AutoMigrate: true}
	}

	d, err := db.Open(context.Background(), cfg, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })

	if cfg.Driver != "sqlite" {
		if err := d.Reset(context.Background(), tables); err != nil {
			t.Fatal(err)
		}
	}
	return d
}
