package kvstore

import (
	"context"
	"errors"

	"platrium/internal/infra/telemetry"
)

// measured reports how long a store takes.
type measured struct {
	KVStore
	system string
}

// ReadTx implements KVStore.
func (m measured) ReadTx(ctx context.Context, fn func(tx Tx) error) error {
	return m.tx(ctx, "read", m.KVStore.ReadTx, fn)
}

// WriteTx implements KVStore.
func (m measured) WriteTx(ctx context.Context, fn func(tx Tx) error) error {
	return m.tx(ctx, "write", m.KVStore.WriteTx, fn)
}

func (m measured) tx(ctx context.Context, operation string, do func(context.Context, func(Tx) error) error, fn func(Tx) error) error {
	return telemetry.Store(ctx, m.system, operation, func(ctx context.Context) (string, error) {
		runs := 0
		var own error
		err := do(ctx, func(tx Tx) error {
			runs++
			own = fn(tx)
			return own
		})
		switch {
		// What fn doesn't like is no failure of the store. It may be about what is in it.
		case err == nil || own != nil && errors.Is(err, own):
			if runs > 1 { // somebody else changed the same
				return "retried", err
			}
			return "ok", err
		}
		return telemetry.Outcome(err), err
	})
}

// Scan implements KVStore.
func (m measured) Scan(ctx context.Context, ns Namespace, cursor string, limit int) (entries []Entry, next string, err error) {
	err = telemetry.Store(ctx, m.system, "scan", func(ctx context.Context) (string, error) {
		entries, next, err = m.KVStore.Scan(ctx, ns, cursor, limit)
		return telemetry.Outcome(err), err
	})
	return entries, next, err
}
