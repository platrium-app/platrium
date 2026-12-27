package kvstore

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestDrivers runs the same tests with every store.
func TestDrivers(t *testing.T) {
	stores := map[string]func(*testing.T) KVStore{
		"badger": func(t *testing.T) KVStore {
			s, err := NewInMemoryStore()
			if err != nil {
				t.Fatal(err)
			}
			return s
		},
		"dynamodb": func(t *testing.T) KVStore { return openDynamo(t, "platrium-test-"+rand.Text()) },
	}
	tests := map[string]func(*testing.T, KVStore){
		"scan": testScan, "conflicts": testConflicts, "transactions": testTx, "stale reads": testStaleReads, "expiry": testExpiry, "size": testSize,
	}
	for name, open := range stores {
		t.Run(name, func(t *testing.T) {
			for what, test := range tests {
				t.Run(what, func(t *testing.T) {
					s := open(t)
					t.Cleanup(func() { s.Close() })
					test(t, s)
				})
			}
		})
	}
}

// openDynamo opens a table in DynamoDB Local. It is skipped without one.
func openDynamo(t *testing.T, table string) KVStore {
	t.Helper()
	address := os.Getenv("PLATRIUM_TEST_DYNAMODB_URL")
	if address == "" {
		t.Skip("PLATRIUM_TEST_DYNAMODB_URL is not set")
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	s, err := Open(t.Context(), Config{Backend: "dynamodb", DynamoDB: DynamoDBConfig{Table: table, Region: "eu-central-1", Endpoint: address}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func key(id string) Key { return Key{Namespace: NSChunkMetadata, ID: id} }

func write(t *testing.T, s KVStore, fn func(Tx) error) {
	t.Helper()
	if err := s.WriteTx(t.Context(), fn); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, s KVStore, ids ...string) (out map[string][]byte) {
	t.Helper()
	keys := make([]Key, len(ids))
	for i, id := range ids {
		keys[i] = key(id)
	}
	if err := s.ReadTx(t.Context(), func(tx Tx) (err error) { out, err = tx.MultiGet(keys); return err }); err != nil {
		t.Fatal(err)
	}
	return out
}

func testTx(t *testing.T, s KVStore) {
	write(t, s, func(tx Tx) error {
		if _, err := tx.Get(key("a")); !errors.Is(err, ErrNotFound) {
			t.Errorf("a key that isn't there: %v", err)
		}
		return tx.MultiSet(map[Key][]byte{key("a"): []byte("1"), key("b"): {}, {NSManifest, "a"}: []byte("other")})
	})
	if got := read(t, s, "a", "b", "c", "a"); len(got) != 2 || string(got["a"]) != "1" || got["b"] == nil {
		t.Errorf("%q", got)
	}
	write(t, s, func(tx Tx) error {
		if err := errors.Join(tx.Set(key("a"), []byte("2")), tx.MultiDelete([]Key{key("b"), key("c")})); err != nil {
			return err
		}
		a, err := tx.Get(key("a"))
		_, gone := tx.Get(key("b"))
		if string(a) != "2" || !errors.Is(gone, ErrNotFound) {
			t.Errorf("a transaction doesn't see its own changes: %q, %v", a, gone)
		}
		return err
	})
	if got := read(t, s, "a", "b"); len(got) != 1 || string(got["a"]) != "2" {
		t.Errorf("%q", got)
	}
	no := errors.New("no")
	if err := s.WriteTx(t.Context(), func(tx Tx) error { return errors.Join(tx.Set(key("a"), nil), no) }); !errors.Is(err, no) {
		t.Error(err)
	}
	if got := read(t, s, "a"); string(got["a"]) != "2" {
		t.Errorf("a transaction that failed changed something: %q", got)
	}
}

// What was only read counts as well, and so does what wasn't there.
func testStaleReads(t *testing.T, s KVStore) {
	write(t, s, func(tx Tx) error { return tx.Set(key("a"), []byte("1")) })
	for _, change := range []func(Tx) error{
		func(tx Tx) error { return tx.Set(key("a"), []byte("1")) },
		func(tx Tx) error { return tx.Delete(key("a")) },
		func(tx Tx) error { return tx.Set(key("a"), []byte("1")) },
		func(tx Tx) error { return tx.Set(key("new"), nil) },
	} {
		runs := 0
		write(t, s, func(tx Tx) error {
			runs++
			if _, err := tx.MultiGet([]Key{key("a"), key("new")}); err != nil {
				return err
			}
			if runs == 1 {
				write(t, s, change)
			}
			return tx.Set(key("b"), nil)
		})
		if runs != 2 {
			t.Errorf("it ran %d times", runs)
		}
	}
}

func testExpiry(t *testing.T, s KVStore) {
	write(t, s, func(tx Tx) error {
		return errors.Join(tx.Set(key("soon"), []byte("x"), WithTTL(2*time.Second)), tx.Set(key("later"), []byte("x"), WithTTL(time.Hour)))
	})
	if got := read(t, s, "soon", "later"); len(got) != 2 {
		t.Errorf("%q", got)
	}
	time.Sleep(2100 * time.Millisecond)
	if got := read(t, s, "soon", "later"); len(got) != 1 || got["later"] == nil {
		t.Errorf("%q", got)
	}
	if entries, _, err := s.Scan(t.Context(), NSChunkMetadata, "", 10); err != nil || len(entries) != 1 {
		t.Errorf("%v, %v", entries, err)
	}
	write(t, s, func(tx Tx) error {
		if _, err := tx.Get(key("soon")); !errors.Is(err, ErrNotFound) {
			t.Error(err)
		}
		return tx.Set(key("soon"), []byte("again"))
	})
	if got := read(t, s, "soon"); string(got["soon"]) != "again" {
		t.Errorf("%q", got)
	}
}

// As much as the biggest transactions there are: 100 chunks, and 64 pages of a manifest.
func testSize(t *testing.T, s KVStore) {
	many := map[Key][]byte{}
	for i := range 100 {
		many[key(fmt.Sprintf("%x-%d", i%16, i))] = make([]byte, 8<<10)
	}
	for range 2 {
		write(t, s, func(tx Tx) error {
			if _, err := tx.MultiGet(slices.Collect(maps.Keys(many))); err != nil {
				return err
			}
			return tx.MultiSet(many)
		})
	}
	var ids []string
	for k := range many {
		ids = append(ids, k.ID)
	}
	for i := range 150 {
		ids = append(ids, fmt.Sprintf("none-%d", i))
	}
	if got := read(t, s, ids...); len(got) != len(many) {
		t.Errorf("%d of %d", len(got), len(many))
	}
}

func testScan(t *testing.T, s KVStore) {
	ctx := context.Background()
	const n = 25
	err := s.WriteTx(ctx, func(tx Tx) error {
		for i := range n {
			id := fmt.Sprintf("%03d", i)
			if err := tx.Set(Key{Namespace: NSChunkMetadata, ID: id}, []byte("v"+id)); err != nil {
				return err
			}
		}
		// Neighbours on both sides, and an ID that starts with another one.
		for _, k := range []Key{{NSAuthCode, "x"}, {NSManifest, "x"}, {NSChunkMetadata, "0031"}, {NSChunkMetadata, "Z"}, {NSChunkMetadata, "f"}} {
			if err := tx.Set(k, []byte("x")); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, limit := range []int{1, 7, n + 3, 100} {
		var got []Entry
		for cursor := ""; ; {
			page, next, err := s.Scan(ctx, NSChunkMetadata, cursor, limit)
			if err != nil || len(page) > limit {
				t.Fatalf("limit %d: %d entries, %v", limit, len(page), err)
			}
			got = append(got, page...)
			if next == "" {
				break
			}
			cursor = next
		}
		if len(got) != n+3 || got[0].ID != "000" || string(got[0].Value) != "v000" || got[4].ID != "0031" {
			t.Errorf("limit %d: %d entries: %v", limit, len(got), got)
		}
		for i := 1; i < len(got); i++ {
			if got[i-1].ID >= got[i].ID {
				t.Errorf("limit %d: %q then %q", limit, got[i-1].ID, got[i].ID)
			}
		}
	}
	if page, next, err := s.Scan(ctx, NSInstanceConfig, "", 10); err != nil || len(page) != 0 || next != "" {
		t.Errorf("empty namespace: %v, %q, %v", page, next, err)
	}
	if _, _, err := s.Scan(ctx, NSChunkMetadata, "", 0); err == nil {
		t.Error("a limit of 0 must be refused")
	}
}

// Writers that read and change the same key all get through, and none undoes another.
func testConflicts(t *testing.T, s KVStore) {
	ctx := context.Background()
	key := Key{Namespace: NSInstanceConfig, ID: "counter"}
	const writers, each = 4, 25
	var wg sync.WaitGroup
	for range writers {
		wg.Go(func() {
			for range each {
				err := s.WriteTx(ctx, func(tx Tx) error {
					var n uint64
					switch b, err := tx.Get(key); {
					case err == nil:
						n = binary.BigEndian.Uint64(b)
					case !errors.Is(err, ErrNotFound):
						return err
					}
					return tx.Set(key, binary.BigEndian.AppendUint64(nil, n+1))
				})
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	_ = s.ReadTx(ctx, func(tx Tx) error {
		b, err := tx.Get(key)
		if err != nil || binary.BigEndian.Uint64(b) != writers*each {
			t.Errorf("counted %v (%v), want %d", b, err, writers*each)
		}
		return nil
	})
}

func TestDynamoDB(t *testing.T) {
	table := "platrium-test-" + rand.Text()
	// Engines that start together find one table.
	var wg sync.WaitGroup
	s := openDynamo(t, table).(measured).KVStore.(*DynamoDBStore)
	for range 3 {
		wg.Go(func() {
			if err := s.prepare(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	err := s.WriteTx(t.Context(), func(tx Tx) error {
		for i := range dynamoItems + 1 {
			if err := tx.Set(key(fmt.Sprint(i)), nil); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "at most 100 keys") {
		t.Errorf("too many keys: %v", err)
	}
	if err := s.WriteTx(t.Context(), func(tx Tx) error { return tx.Set(key("/x"), nil) }); err == nil {
		t.Error("a scan would never find this ID")
	}
}

func TestDynamoDBSettings(t *testing.T) {
	for want, c := range map[string]DynamoDBConfig{
		"KV_DYNAMODB_TABLE":    {Table: "a b", Region: "eu-central-1"},
		"KV_DYNAMODB_REGION":   {Table: "platrium", Region: "Frankfurt"},
		"KV_DYNAMODB_ENDPOINT": {Table: "platrium", Region: "eu-central-1", Endpoint: "localhost:8000"},
	} {
		if p := (Config{Backend: "dynamodb", DynamoDB: c}).Check(); len(p) != 1 || !strings.HasPrefix(p[0], want) {
			t.Errorf("%s: %q", want, p)
		}
	}
	if p := (Config{Backend: "dynamodb", DynamoDB: DynamoDBConfig{Table: "platrium", Region: "eu-central-1"}}).Check(); len(p) != 0 {
		t.Errorf("%q", p)
	}
}
