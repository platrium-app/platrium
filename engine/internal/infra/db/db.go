// Package db provides the relational (ent) store used by the engine.
//
// Supported drivers: postgres, mysql, mariadb (via the mysql dialect) and
// sqlite (dev and tests only).
package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	atlas "ariga.io/atlas/sql/schema"
	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	entschema "entgo.io/ent/dialect/sql/schema"
	_ "github.com/jackc/pgx/v5/stdlib" // registers "pgx"
	_ "modernc.org/sqlite"             // registers "sqlite"

	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/migrate"
	_ "platrium/internal/infra/db/ent/runtime" // schema defaults and hooks
)

// Config is the SQL database.
type Config struct {
	Driver string `env:"DB_DRIVER,required,notEmpty" help:"The SQL database: postgres, mysql, mariadb or sqlite."`
	DSN    string `env:"DB_DSN,required,notEmpty" help:"How to reach the database, in the format of its driver."`

	MaxOpenConns    int           `env:"DB_MAX_OPEN_CONNS" envDefault:"25" help:"Most database connections open at once. SQLite always uses one."`
	MaxIdleConns    int           `env:"DB_MAX_IDLE_CONNS" envDefault:"5" help:"Most unused database connections to keep open."`
	ConnMaxLifetime time.Duration `env:"DB_CONN_MAX_LIFETIME" envDefault:"30m" help:"How long a database connection is reused, such as 30m."`

	// AutoMigrate creates/updates tables on startup.
	// TODO: Alpha only: replace with versioned migrations before the first deployment.
	AutoMigrate bool `env:"DB_AUTO_MIGRATE" envDefault:"true" help:"Create and update tables at startup."`
}

// DB wraps the ent client and the underlying pool.
type DB struct {
	*ent.Client
	sqlDB   *sql.DB
	dialect string
	// nameIndexed is true if NameContains can use an index.
	nameIndexed bool
	// DriveChanged, if set, is told about every change in a drive after it was committed,
	// with the drive's new generation. It must not wait for anything: whoever made the
	// change does.
	DriveChanged func(driveID string, generation int64)
}

// Option adjusts how Open builds the client.
type Option func(*openOptions)

type openOptions struct {
	wrap func(dialect.Driver) dialect.Driver
}

// WithDriverWrapper wraps the ent driver, for instrumentation. Tests use it to
// count statements.
func WithDriverWrapper(wrap func(dialect.Driver) dialect.Driver) Option {
	return func(o *openOptions) { o.wrap = wrap }
}

// Open connects, verifies connectivity and (optionally) migrates the schema.
func Open(ctx context.Context, cfg Config, opts ...Option) (*DB, error) {
	src := source{Config: cfg}
	for _, opt := range opts {
		opt(&src.openOptions)
	}
	build, ok := drivers[cfg.DriverName()]
	if !ok {
		return nil, fmt.Errorf("unsupported db driver: %s", cfg.Driver)
	}
	return build(src).Open(ctx)
}

// connect does what opening has in common for all drivers. driverName is the
// name in database/sql.
func (s source) connect(ctx context.Context, driverName, dialectName string) (*DB, error) {
	sqlDB, err := sql.Open(driverName, s.DSN)
	if err != nil {
		return nil, fmt.Errorf("failed to open %s database: %w", s.Driver, err)
	}
	if dialectName == dialect.SQLite {
		sqlDB.SetMaxOpenConns(s.MaxOpenConns)
	}
	sqlDB.SetMaxIdleConns(s.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(s.ConnMaxLifetime)

	if err := sqlDB.PingContext(ctx); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("failed to connect to %s database: %w", s.Driver, err)
	}

	drv := measure(entsql.OpenDB(dialectName, sqlDB))
	if s.wrap != nil {
		drv = s.wrap(drv)
	}
	client := ent.NewClient(ent.Driver(drv))
	guardDrives(client)
	d := &DB{Client: client, sqlDB: sqlDB, dialect: dialectName}

	if s.AutoMigrate {
		err = d.setUp(ctx)
	}
	if err == nil {
		err = d.withConn(ctx, func(ctx context.Context, conn *sql.Conn) (err error) {
			d.nameIndexed, err = d.hasNameIndex(ctx, conn)
			return err
		})
	}
	if err != nil {
		client.Close()
		return nil, err
	}
	if dialectName != dialect.SQLite { // now that nothing needs a second connection
		sqlDB.SetMaxOpenConns(s.MaxOpenConns)
	}
	return d, nil
}

// migrate creates and updates the tables. On Postgres, ent leaves out the collation that
// a column's type asks for (see schema.binaryType), so this adds it.
func (d *DB) migrate(ctx context.Context) error {
	if d.dialect != dialect.Postgres {
		return d.Schema.Create(ctx)
	}
	collations := map[[2]string]string{}
	for _, t := range migrate.Tables {
		for _, c := range t.Columns {
			if _, collation, ok := strings.Cut(c.SchemaType[dialect.Postgres], " COLLATE "); ok {
				collations[[2]string{t.Name, c.Name}] = collation
			}
		}
	}
	return d.Schema.Create(ctx, entschema.WithDiffHook(func(next entschema.Differ) entschema.Differ {
		return entschema.DiffFunc(func(current, desired *atlas.Schema) ([]atlas.Change, error) {
			for _, t := range desired.Tables {
				for _, c := range t.Columns {
					if collation, ok := collations[[2]string{t.Name, c.Name}]; ok {
						c.SetCollation(collation)
					}
				}
			}
			return next.Diff(current, desired)
		})
	}))
}

// Ping asks the database for an answer.
func (d *DB) Ping(ctx context.Context) error { return d.sqlDB.PingContext(ctx) }

// Close releases the connection pool.
func (d *DB) Close() error {
	return d.Client.Close()
}

// WithTx runs fn inside a transaction, committing on success and rolling back
// on error or panic. Pass tx.Client() to stores so the same code runs inside
// or outside a transaction.
func (d *DB) WithTx(ctx context.Context, fn func(tx *ent.Tx) error) error {
	return d.runTx(ctx, nil, fn)
}

// WithTxOpts is WithTx with explicit transaction options. Use
// sql.LevelReadCommitted for transactions that take a row lock and then must
// observe other transactions' committed work: under MySQL/MariaDB's default
// REPEATABLE READ, reads after the lock would still see the pre-lock snapshot.
// SQLite ignores the requested isolation (it serializes writers).
func (d *DB) WithTxOpts(ctx context.Context, opts *sql.TxOptions, fn func(tx *ent.Tx) error) error {
	if opts != nil && d.dialect == dialect.SQLite {
		opts = nil
	}
	return d.runTx(ctx, opts, fn)
}

func (d *DB) runTx(ctx context.Context, opts *sql.TxOptions, fn func(tx *ent.Tx) error) (err error) {
	tx, err := d.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
	}()
	if err := fn(tx); err != nil {
		if rerr := tx.Rollback(); rerr != nil {
			err = fmt.Errorf("%w (rollback failed: %v)", err, rerr)
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback() // a commit hook may have refused, and the transaction is still open
		return err
	}
	return nil
}

// Reset empties all tables, ignoring foreign keys. It exists for test
// harnesses that share one real database between tests and must never be
// called outside tests.
func (d *DB) Reset(ctx context.Context) error {
	conn, err := d.sqlDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	switch d.dialect {
	case dialect.Postgres:
		quoted := make([]string, len(migrate.Tables))
		for i, t := range migrate.Tables {
			quoted[i] = `"` + t.Name + `"`
		}
		_, err = conn.ExecContext(ctx, "TRUNCATE "+strings.Join(quoted, ", "))
		return err
	case dialect.MySQL:
		if _, err := conn.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS=0"); err != nil {
			return err
		}
		defer conn.ExecContext(ctx, "SET FOREIGN_KEY_CHECKS=1")
		for _, t := range migrate.Tables {
			if _, err := conn.ExecContext(ctx, "TRUNCATE TABLE `"+t.Name+"`"); err != nil {
				return err
			}
		}
		return nil
	default:
		return fmt.Errorf("reset is not supported for dialect %s", d.dialect)
	}
}

// RowLocks reports whether SELECT ... FOR UPDATE is available. SQLite has no
// row locks, but it serializes writers, so skipping the lock there is safe.
// Stores use it to take the one portable concurrency primitive (locking a
// parent row) only where it exists:
//
//	q := tx.Tenant.Query().Where(...)
//	if d.RowLocks() { q = q.ForUpdate() }
func (d *DB) RowLocks() bool {
	return d.dialect != dialect.SQLite
}

// Rebind rewrites '?' placeholders to the backend's native form ($1, $2, ...
// on Postgres). Use it for the few raw SQL queries; ent's builders already
// handle placeholders. Only use it on queries that contain no literal '?'.
func (d *DB) Rebind(query string) string {
	if d.dialect != dialect.Postgres {
		return query
	}
	var b strings.Builder
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			fmt.Fprintf(&b, "$%d", n)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
