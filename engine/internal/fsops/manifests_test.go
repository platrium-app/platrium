package fsops_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"platrium/internal/fsops"
	"platrium/internal/infra/kvstore"
)

func newManifestStore(t *testing.T) *fsops.ManifestStore {
	t.Helper()
	kv, err := kvstore.NewInMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kv.Close() })
	return fsops.NewManifestStore(kv)
}

func hashes(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = hashN(i)
	}
	return out
}

func TestManifestRoundTrip(t *testing.T) {
	ctx := context.Background()
	m := newManifestStore(t)

	// Around the inline limit (4), page boundary (256) and several pages.
	for _, n := range []int{0, 1, 4, 5, 255, 256, 257, 512, 1000} {
		want := hashes(n)
		ref, err := m.Put(ctx, "v1", "org", want)
		if err != nil {
			t.Fatalf("%d chunks: %v", n, err)
		}
		if ref.Chunks() != n {
			t.Fatalf("%d chunks: ref says %d", n, ref.Chunks())
		}
		if paged := ref.StoreID() != ""; paged != (n > 4) {
			t.Fatalf("%d chunks: paged=%v", n, paged)
		}
		got, err := m.Chunks(ctx, ref, 0, n+10)
		if err != nil || !slices.Equal(got, fsops.ChunkIDs("org", want)) {
			t.Fatalf("%d chunks: read back %d hashes, err %v", n, len(got), err)
		}

		// The ref survives storage and parsing.
		parsed, err := fsops.ParseManifestRef(ref.Bytes())
		if err != nil || parsed.Chunks() != n || parsed.StoreID() != ref.StoreID() || parsed.Owner() != "org" {
			t.Fatalf("%d chunks: reparsed %v, %v", n, parsed, err)
		}
	}
}

func TestManifestChunkWindows(t *testing.T) {
	ctx := context.Background()
	m := newManifestStore(t)
	all := hashes(600)
	ref, err := m.Put(ctx, "v1", "org", all)
	if err != nil {
		t.Fatal(err)
	}

	for _, w := range [][2]int{{0, 1}, {255, 2}, {256, 256}, {250, 20}, {0, 512}, {599, 5}, {600, 3}, {100, 0}} {
		first, count := w[0], w[1]
		got, err := m.Chunks(ctx, ref, first, count)
		if err != nil {
			t.Fatalf("window %v: %v", w, err)
		}
		want := all[min(first, len(all)):min(first+count, len(all))]
		if !slices.Equal(got, fsops.ChunkIDs("org", want)) {
			t.Errorf("window %v: got %d hashes, want %d", w, len(got), len(want))
		}
	}
	if _, err := m.Chunks(ctx, ref, 601, 1); err == nil {
		t.Error("first beyond the end must fail")
	}
	if _, err := m.Chunks(ctx, ref, -1, 1); err == nil {
		t.Error("negative first must fail")
	}
}

// A retried commit writes the same pages, and no other upload ever does, so pages
// can be deleted with the last version that refers to them.
func TestManifestBelongsToOneUpload(t *testing.T) {
	ctx := context.Background()
	m := newManifestStore(t)
	a, _ := m.Put(ctx, "v1", "org", hashes(300))
	b, _ := m.Put(ctx, "v1", "org", hashes(300))
	if string(a.Bytes()) != string(b.Bytes()) {
		t.Error("the same upload must give the same ref")
	}
	c, _ := m.Put(ctx, "v2", "org", hashes(300))
	if c.StoreID() == a.StoreID() {
		t.Error("another upload of the same content must have its own pages")
	}
	other := hashes(300)
	other[150] = hashA
	d, _ := m.Put(ctx, "v1", "org", other)
	if d.StoreID() == a.StoreID() {
		t.Error("different chunks must give a different ref")
	}
}

func TestManifestRejectsBadInput(t *testing.T) {
	ctx := context.Background()
	m := newManifestStore(t)
	for _, bad := range [][]string{{"zz"}, {"aabb"}, {hashA + "00"}} {
		if _, err := m.Put(ctx, "v1", "org", bad); err == nil {
			t.Errorf("hash %q must be rejected", bad)
		}
	}
	for _, owner := range []string{"", "a:b", strings.Repeat("x", 256)} {
		for _, n := range []int{1, 300} {
			if _, err := m.Put(ctx, "v1", owner, hashes(n)); err == nil {
				t.Errorf("owner %q must be rejected", owner)
			}
		}
	}
	for _, raw := range [][]byte{nil, {}, {9}, {1}, {1, 0}, {1, 3, 111}, {1, 2, 3}, {1, 1, 111, 3}, {2, 3, 0}, {2, 1, 111, 5}} {
		if _, err := fsops.ParseManifestRef(raw); err == nil {
			t.Errorf("ref %v must be rejected", raw)
		}
	}
}

// A 2 TiB file is 524288 chunks, the most the API allows. It must round trip.
func TestManifestAtMaxFileSize(t *testing.T) {
	ctx := context.Background()
	m := newManifestStore(t)
	const n = 524288
	all := hashes(n)
	ref, err := m.Put(ctx, "v1", "org", all)
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.Chunks(ctx, ref, n-2, 10)
	if err != nil || !slices.Equal(got, fsops.ChunkIDs("org", all[n-2:])) {
		t.Fatalf("tail: n=%d err=%v", len(got), err)
	}
}
