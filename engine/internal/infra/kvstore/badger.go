package kvstore

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/dgraph-io/badger/v4"
)

// maxAttempts bounds how often a write transaction is tried when others keep
// changing what it read.
const maxAttempts = 20

// BadgerConfig is the configuration of the embedded store.
type BadgerConfig struct {
	Path string `env:"KV_BADGER_PATH" help:"The folder Badger keeps its files in. Required with KV_BACKEND=badger."`
}

// badgerDriver opens the embedded store.
type badgerDriver struct{ cfg BadgerConfig }

// Shareable is false: Badger locks its folder.
func (badgerDriver) Shareable() bool { return false }

func (d badgerDriver) Check() []string {
	if d.cfg.Path == "" {
		return []string{"KV_BADGER_PATH is not set, and KV_BACKEND=badger needs it."}
	}
	return nil
}

func (d badgerDriver) Open(context.Context) (KVStore, error) {
	db, err := badger.Open(badger.DefaultOptions(d.cfg.Path))
	if err != nil {
		return nil, err
	}
	return &BadgerStore{db: db}, nil
}

type BadgerStore struct {
	db *badger.DB
}

// Ensure BadgerStore implements KVStore
var _ KVStore = (*BadgerStore)(nil)

// NewInMemoryStore returns a Badger store that lives in RAM, for tests.
func NewInMemoryStore() (*BadgerStore, error) {
	db, err := badger.Open(badger.DefaultOptions("").WithInMemory(true).WithLoggingLevel(badger.ERROR))
	if err != nil {
		return nil, err
	}
	return &BadgerStore{db: db}, nil
}

func (b *BadgerStore) ReadTx(ctx context.Context, fn func(tx Tx) error) error {
	return b.db.View(func(txn *badger.Txn) error {
		return fn(&BadgerTx{txn: txn})
	})
}

type BadgerTx struct {
	txn *badger.Txn
}

var _ Tx = (*BadgerTx)(nil)

func (t *BadgerTx) Get(key Key) ([]byte, error) {
	item, err := t.txn.Get([]byte(key.String()))
	if errors.Is(err, badger.ErrKeyNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return item.ValueCopy(nil)
}

func (t *BadgerTx) MultiGet(keys []Key) (map[string][]byte, error) {
	res := make(map[string][]byte, len(keys))
	for _, k := range keys {
		val, err := t.Get(k)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		res[k.ID] = val // Return the ID without the namespace to the caller
	}
	return res, nil
}

func (t *BadgerTx) Set(key Key, value []byte, opts ...SetOption) error {
	options := &SetOptions{}
	for _, opt := range opts {
		opt(options)
	}

	finalKey := []byte(key.String())
	if options.TTL > 0 {
		e := badger.NewEntry(finalKey, value).WithTTL(options.TTL)
		return t.txn.SetEntry(e)
	}
	return t.txn.Set(finalKey, value)
}

func (t *BadgerTx) MultiSet(kvs map[Key][]byte, opts ...SetOption) error {
	for k, v := range kvs {
		if err := t.Set(k, v, opts...); err != nil {
			return err
		}
	}
	return nil
}

func (t *BadgerTx) Delete(key Key) error {
	return t.txn.Delete([]byte(key.String()))
}

func (t *BadgerTx) MultiDelete(keys []Key) error {
	for _, k := range keys {
		if err := t.Delete(k); err != nil {
			return err
		}
	}
	return nil
}

func (b *BadgerStore) WriteTx(ctx context.Context, fn func(tx Tx) error) error {
	for attempt := 1; ; attempt++ {
		err := b.db.Update(func(txn *badger.Txn) error {
			return fn(&BadgerTx{txn: txn})
		})
		if !errors.Is(err, badger.ErrConflict) || attempt == maxAttempts {
			return err
		}
		// A random pause, so that writers that collided don't do it again in step.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(rand.N(time.Duration(attempt) * time.Millisecond)):
		}
	}
}

// Scan implements KVStore.
func (b *BadgerStore) Scan(ctx context.Context, ns Namespace, cursor string, limit int) (entries []Entry, next string, err error) {
	if limit < 1 {
		return nil, "", errors.New("kvstore: a scan needs a limit of at least 1")
	}
	prefix := []byte(Key{Namespace: ns}.String())
	start := prefix
	if cursor != "" {
		// The smallest key after the cursor's.
		start = append([]byte(Key{Namespace: ns, ID: cursor}.String()), 0)
	}
	err = b.db.View(func(txn *badger.Txn) error {
		opts := badger.DefaultIteratorOptions
		opts.Prefix = prefix
		opts.PrefetchSize = min(limit, opts.PrefetchSize)
		it := txn.NewIterator(opts)
		defer it.Close()
		for it.Seek(start); it.Valid(); it.Next() {
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(entries) == limit {
				next = entries[limit-1].ID
				return nil
			}
			value, err := it.Item().ValueCopy(nil)
			if err != nil {
				return err
			}
			entries = append(entries, Entry{ID: string(it.Item().Key()[len(prefix):]), Value: value})
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return entries, next, nil
}

// Close gracefully shuts down the database. Should be called on application exit.
func (b *BadgerStore) Close() error {
	return b.db.Close()
}
