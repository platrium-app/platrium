package kvstore

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"testing"
)

func newStore(t *testing.T) *BadgerStore {
	t.Helper()
	s, err := NewInMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestScanPagesThroughOneNamespace(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	const n = 25
	err := s.WriteTx(ctx, func(tx Tx) error {
		for i := range n {
			id := fmt.Sprintf("%03d", i)
			if err := tx.Set(Key{Namespace: NSChunkMetadata, ID: id}, []byte("v"+id)); err != nil {
				return err
			}
		}
		// Neighbours on both sides, and an ID that starts with another one.
		for _, k := range []Key{{NSAuthCode, "x"}, {NSManifest, "x"}, {NSChunkMetadata, "0031"}} {
			if err := tx.Set(k, []byte("x")); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, limit := range []int{1, 7, n + 1, 100} {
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
		if len(got) != n+1 || got[0].ID != "000" || string(got[0].Value) != "v000" || got[4].ID != "0031" {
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
func TestWriteTxRetriesConflicts(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	key := Key{Namespace: NSInstanceConfig, ID: "counter"}
	const writers, each = 4, 50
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
