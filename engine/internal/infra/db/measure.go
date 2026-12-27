package db

import (
	"context"
	stdsql "database/sql"
	"errors"
	"strings"

	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/sql"
	"entgo.io/ent/dialect/sql/sqlgraph"

	"platrium/internal/infra/telemetry"
)

// measured reports how long statements take, with and without a transaction.
type measured struct {
	dialect.Driver
	statements
}

func measure(d dialect.Driver) dialect.Driver {
	system := d.Dialect()
	switch system { // OpenTelemetry has other names for these
	case dialect.SQLite:
		system = "sqlite"
	case dialect.Postgres:
		system = "postgresql"
	}
	return measured{d, statements{d, system}}
}

func (d measured) Exec(ctx context.Context, query string, args, v any) error {
	return d.statements.Exec(ctx, query, args, v)
}

func (d measured) Query(ctx context.Context, query string, args, v any) error {
	return d.statements.Query(ctx, query, args, v)
}

func (d measured) Tx(ctx context.Context) (dialect.Tx, error) { return d.BeginTx(ctx, nil) }

func (d measured) BeginTx(ctx context.Context, opts *sql.TxOptions) (tx dialect.Tx, err error) {
	err = d.time(ctx, "BEGIN", func(ctx context.Context) error {
		if b, ok := d.Driver.(interface {
			BeginTx(context.Context, *sql.TxOptions) (dialect.Tx, error)
		}); ok {
			tx, err = b.BeginTx(ctx, opts)
		} else {
			tx, err = d.Driver.Tx(ctx)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return measuredTx{tx, statements{tx, d.system}, ctx}, nil
}

type measuredTx struct {
	dialect.Tx
	statements
	ctx context.Context
}

func (t measuredTx) Exec(ctx context.Context, query string, args, v any) error {
	return t.statements.Exec(ctx, query, args, v)
}

func (t measuredTx) Query(ctx context.Context, query string, args, v any) error {
	return t.statements.Query(ctx, query, args, v)
}

func (t measuredTx) Commit() error {
	return t.time(t.ctx, "COMMIT", func(context.Context) error { return t.Tx.Commit() })
}

// statements are those of a driver or a transaction.
type statements struct {
	on     dialect.ExecQuerier
	system string
}

func (s statements) Exec(ctx context.Context, query string, args, v any) error {
	return s.time(ctx, operation(query), func(ctx context.Context) error { return s.on.Exec(ctx, query, args, v) })
}

func (s statements) Query(ctx context.Context, query string, args, v any) error {
	return s.time(ctx, operation(query), func(ctx context.Context) error { return s.on.Query(ctx, query, args, v) })
}

// ExecContext and QueryContext are what ent has for statements of our own.
func (s statements) ExecContext(ctx context.Context, query string, args ...any) (res stdsql.Result, err error) {
	err = s.time(ctx, operation(query), func(ctx context.Context) error {
		on, ok := s.on.(interface {
			ExecContext(context.Context, string, ...any) (stdsql.Result, error)
		})
		if !ok {
			return errors.New("the database driver has no ExecContext")
		}
		res, err = on.ExecContext(ctx, query, args...)
		return err
	})
	return res, err
}

func (s statements) QueryContext(ctx context.Context, query string, args ...any) (rows *stdsql.Rows, err error) {
	err = s.time(ctx, operation(query), func(ctx context.Context) error {
		on, ok := s.on.(interface {
			QueryContext(context.Context, string, ...any) (*stdsql.Rows, error)
		})
		if !ok {
			return errors.New("the database driver has no QueryContext")
		}
		rows, err = on.QueryContext(ctx, query, args...)
		return err
	})
	return rows, err
}

func (s statements) time(ctx context.Context, operation string, do func(context.Context) error) error {
	return telemetry.Store(ctx, s.system, operation, func(ctx context.Context) (string, error) {
		err := do(ctx)
		if sqlgraph.IsConstraintError(err) {
			return "conflict", err
		}
		return telemetry.Outcome(err), err
	})
}

// operation is the first word of a statement, if it is one of the usual.
func operation(query string) string {
	word, _, _ := strings.Cut(strings.TrimSpace(query), " ")
	switch word = strings.ToUpper(word); word {
	case "SELECT", "INSERT", "UPDATE", "DELETE", "WITH":
		return word
	}
	return "other"
}

// Connections is how many connections to the database this process uses, keeps ready, and
// may have. That is 0 without a limit.
func (d *DB) Connections() (used, idle, limit int) {
	s := d.sqlDB.Stats()
	return s.InUse, s.Idle, s.MaxOpenConnections
}
