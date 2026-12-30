package kvstore

import (
	"context"
	"errors"
)

// ErrNotFound is returned by Tx.Get when the key does not exist or has expired.
var ErrNotFound = errors.New("kvstore: key not found")

var errLimit = errors.New("kvstore: a scan needs a limit of at least 1")

// Namespace defines a strongly-typed enum for KV store prefixes.
type Namespace string

// These constants are used to globally guarantee collision-free prefixes.
const (
	NSAttachedFSWrites Namespace = "afsw" // move to microservice, use its internal DB?
	NSManifest         Namespace = "mfst"
	NSInstanceConfig   Namespace = "icfg"
	NSChunkMetadata    Namespace = "chnk"
	NSChunksByBackend  Namespace = "chin" // which chunks a storage backend has
	NSAuthCode         Namespace = "acod" // single-use native client authorization codes
	NSUsedAssertion    Namespace = "asrt" // SAML assertions that somebody signed in with
)

// Key strictly enforces that every KV operation is Namespaced, completely
// preventing global namespace pollution at compile-time.
//
// An ID starts with a letter, a digit, a dash or an underscore. DynamoDB spreads the keys
// by that character.
type Key struct {
	Namespace Namespace
	ID        string
}

// String returns the formatted key string for underlying DBs.
func (k Key) String() string {
	return string(k.Namespace) + ":" + k.ID
}

// Entry is a key and its value, as a scan returns them.
type Entry struct {
	ID    string // without the namespace
	Value []byte
}

// Tx defines atomic transactional operations.
type Tx interface {
	Get(key Key) ([]byte, error)
	MultiGet(keys []Key) (map[string][]byte, error)
	Set(key Key, value []byte, opts ...SetOption) error
	MultiSet(kvs map[Key][]byte, opts ...SetOption) error
	Delete(key Key) error
	MultiDelete(keys []Key) error
}

// KVStore is the entrypoint. It forces all operations into secure transactional closures.
type KVStore interface {
	// ReadTx runs fn. Every key is read as it is at that moment, with all that was
	// committed before. Several keys aren't one snapshot.
	ReadTx(ctx context.Context, fn func(tx Tx) error) error
	// WriteTx runs fn and commits what it wrote. If another transaction changed
	// something fn read, fn runs again from the start, so it must not leave
	// anything behind that a second run doesn't replace.
	//
	// It can use at most 100 keys, with 4 MB in all, which is what DynamoDB allows.
	WriteTx(ctx context.Context, fn func(tx Tx) error) error
	// Scan lists the entries of a namespace in the order of their IDs, up to limit
	// of them, starting after the ID in cursor (empty for the first page). next is
	// the cursor of the following page, and empty when there is none.
	//
	// The pages aren't one snapshot: an entry written meanwhile may be missing, but
	// one that is there throughout is always listed.
	Scan(ctx context.Context, ns Namespace, cursor string, limit int) (entries []Entry, next string, err error)
	Close() error
}
