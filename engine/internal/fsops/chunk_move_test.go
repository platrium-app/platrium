package fsops

import (
	"cmp"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"slices"
	"testing"

	"platrium/internal/infra/kvstore"
)

func chunks(n int) []ChunkID {
	out := make([]ChunkID, n)
	for i := range out {
		out[i] = chunk(fmt.Sprint(i))
	}
	return out
}

func (r *ChunkStore) in(t *testing.T, backendID string, limit int) []ChunkID {
	t.Helper()
	var all []ChunkID
	for cursor := ""; ; {
		page, next, err := r.ListIn(t.Context(), backendID, "", cursor, limit)
		if err != nil || len(page) > limit {
			t.Fatalf("%d, %v", len(page), err)
		}
		all = append(all, page...)
		if next == "" {
			return all
		}
		cursor = next
	}
}

// checkIndex compares the index with the records, which it follows from.
func (r *ChunkStore) checkIndex(t *testing.T) {
	t.Helper()
	want := map[string]bool{}
	for cursor := ""; ; {
		page, next, err := r.ListChunks(t.Context(), cursor, 100)
		if err != nil {
			t.Fatal(err)
		}
		for id, meta := range page {
			for _, c := range meta.Copies(id) {
				want[indexKey(c.BackendID, id).ID] = true
			}
		}
		if cursor = next; next == "" {
			break
		}
	}
	got := map[string]bool{}
	for cursor := ""; ; {
		page, next, err := r.store.Scan(t.Context(), kvstore.NSChunksByBackend, cursor, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range page {
			got[e.ID] = true
		}
		if cursor = next; next == "" {
			break
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("the index has %d entries, want %d: %v, %v", len(got), len(want), got, want)
	}
}

func TestListingTheChunksOfABackend(t *testing.T) {
	r := newChunkStore(t)
	all := chunks(300)
	// The names are the start of each other, and sort before and after.
	backends := []string{"a", "ab", "-a", "Z"}
	want := map[string][]ChunkID{}
	var copies []ChunkCopy
	for i, c := range all {
		id := backends[i%len(backends)]
		c.Owner = []string{"org", "org-2", "Org"}[i%3]
		want[id] = append(want[id], c)
		copies = append(copies, ChunkCopy{ChunkID: c, WriteID: "w", BackendID: id})
	}
	if unused, err := r.AddValidatedChunks(t.Context(), copies); err != nil || len(unused) != 0 {
		t.Fatalf("%v, %v", unused, err)
	}
	for id, chunks := range want {
		slices.SortFunc(chunks, func(a, b ChunkID) int {
			return cmp.Or(cmp.Compare(a.Hash[0], b.Hash[0]), cmp.Compare(a.Owner+":", b.Owner+":"), cmp.Compare(a.Hash, b.Hash))
		})
		for _, limit := range []int{1, 7, 75, 1000} {
			if got := r.in(t, id, limit); !slices.Equal(got, chunks) {
				t.Errorf("%s, %d at a time: got %d chunks, want %d", id, limit, len(got), len(chunks))
			}
		}
	}
	for id, there := range map[string]bool{"a": true, "none": false, "b": false} {
		if any, err := r.AnyIn(t.Context(), id, ""); err != nil || any != there {
			t.Errorf("any in %s: %v, %v", id, any, err)
		}
	}
	r.checkIndex(t)
}

func TestMovingAChunk(t *testing.T) {
	r, ctx := newChunkStore(t), t.Context()
	id := chunks(1)[0]
	first := ChunkCopy{ChunkID: id, WriteID: "first", BackendID: "a"}
	add := func(c ChunkCopy) []ChunkCopy {
		t.Helper()
		unused, err := r.AddValidatedChunks(ctx, []ChunkCopy{c})
		if err != nil {
			t.Fatal(err)
		}
		return unused
	}
	start := func(to string) []ChunkCopy {
		t.Helper()
		started, err := r.StartCopies(ctx, []ChunkCopy{first}, to)
		if err != nil {
			t.Fatal(err)
		}
		return started
	}
	add(first)
	started := start("b")
	if len(started) != 1 || started[0].BackendID != "b" || started[0].WriteID == "first" {
		t.Fatalf("started %v", started)
	}
	second := started[0]
	if again := start("b"); !slices.Equal(again, started) {
		t.Errorf("after a crash it goes on with %v, not %v", again, started)
	}
	if other := start("c"); len(other) != 0 {
		t.Errorf("a third copy: %v", other)
	}
	// Storage reports the new copy before the switch, and both after it.
	if unused := add(second); len(unused) != 0 {
		t.Errorf("the copy on its way would be deleted: %v", unused)
	}
	if m := r.get(t, id); m.Copy(id) != first {
		t.Errorf("switched too early: %+v", m)
	}
	r.checkIndex(t)
	if err := r.ForgetSecondCopies(ctx, started); err != nil || r.get(t, id).Second == (SecondCopy{}) {
		t.Errorf("forgot a copy on its way: %v", err)
	}

	if switched, err := r.SwitchCopies(ctx, []ChunkCopy{{ChunkID: id, WriteID: "other", BackendID: "b"}}); err != nil || len(switched) != 0 {
		t.Errorf("switched to a copy that nobody announced: %v, %v", switched, err)
	}
	for i := range 2 { // the second time, there is nothing to do
		switched, err := r.SwitchCopies(ctx, started)
		if err != nil || len(switched) != 1-i {
			t.Errorf("switched %v, %v", switched, err)
		}
	}
	m := r.get(t, id)
	if m.Copy(id) != second || m.Second.Copy(id) != first || !m.Second.Old {
		t.Errorf("after the switch: %+v", m)
	}
	if unused := append(add(first), add(second)...); len(unused) != 0 {
		t.Errorf("late reports would delete %v", unused)
	}
	if unused := add(ChunkCopy{ChunkID: id, WriteID: "third", BackendID: "a"}); len(unused) != 1 || unused[0].WriteID != "third" {
		t.Errorf("a copy that nobody needs: %v", unused)
	}
	if any, err := r.AnyIn(ctx, "a", ""); err != nil || !any {
		t.Errorf("the old copy is still in it: %v, %v", any, err)
	}
	if stopped, err := r.StopCopies(ctx, []ChunkCopy{first, second}); err != nil || len(stopped) != 0 {
		t.Errorf("stopped %v, %v", stopped, err)
	}
	if err := r.ForgetSecondCopies(ctx, []ChunkCopy{first}); err != nil {
		t.Fatal(err)
	}
	if m := r.get(t, id); m.Copy(id) != second || m.Second != (SecondCopy{}) {
		t.Errorf("at the end: %+v", m)
	}
	if any, err := r.AnyIn(ctx, "a", ""); err != nil || any {
		t.Errorf("nothing is in it any more: %v, %v", any, err)
	}
	r.checkIndex(t)
}

func TestGivingUpACopy(t *testing.T) {
	r, ctx := newChunkStore(t), t.Context()
	id := chunks(1)[0]
	first := ChunkCopy{ChunkID: id, WriteID: "first", BackendID: "a"}
	if _, err := r.AddValidatedChunks(ctx, []ChunkCopy{first}); err != nil {
		t.Fatal(err)
	}
	started, err := r.StartCopies(ctx, []ChunkCopy{first}, "b")
	if err != nil {
		t.Fatal(err)
	}
	if stopped, err := r.StopCopies(ctx, started); err != nil || !slices.Equal(stopped, started) {
		t.Errorf("stopped %v, %v", stopped, err)
	}
	// Its bytes may be gone, so whoever was still writing it must not switch to it.
	if switched, err := r.SwitchCopies(ctx, started); err != nil || len(switched) != 0 {
		t.Errorf("switched %v, %v", switched, err)
	}
	if again, err := r.StartCopies(ctx, []ChunkCopy{first}, "b"); err != nil || len(again) != 0 {
		t.Errorf("started again before it was deleted: %v, %v", again, err)
	}
	if err := r.ForgetSecondCopies(ctx, started); err != nil {
		t.Fatal(err)
	}
	if again, err := r.StartCopies(ctx, []ChunkCopy{first}, "b"); err != nil || len(again) != 1 || again[0] == started[0] {
		t.Errorf("a new copy: %v, %v", again, err)
	}
	r.checkIndex(t)
}

// Whatever happens in whatever order, no copy that counts is ever among those to delete, and
// no copy is forgotten that nobody was told to delete.
func TestChunksInEveryOrder(t *testing.T) {
	ctx := t.Context()
	seeds := 400
	if os.Getenv("PLATRIUM_TEST_DYNAMODB_URL") != "" {
		seeds = 20
	}
	r, all := newChunkStore(t), chunks(seeds)
	for seed, id := range all {
		rnd := rand.New(rand.NewPCG(uint64(seed), 0))
		stored := map[ChunkCopy]bool{} // what storage has
		writes := 0
		var marked, known []ChunkCopy
		check := func(err error) {
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
		}
		remove := func(copies []ChunkCopy) {
			for _, c := range copies {
				delete(stored, c)
			}
		}
		record := func() *ChunkMetadata {
			got, err := r.GetChunks(ctx, []ChunkID{id})
			check(err)
			return got[id]
		}
		for range 40 {
			switch m := record(); rnd.IntN(9) {
			case 0: // somebody uploads it
				if m != nil && m.State == ChunkStateValidated {
					break
				}
				writes++
				c := ChunkCopy{ChunkID: id, WriteID: fmt.Sprint("w", writes), BackendID: []string{"a", "b"}[rnd.IntN(2)]}
				stored[c] = true
				unused, err := r.AddValidatedChunks(ctx, []ChunkCopy{c})
				check(err)
				remove(unused)
			case 1: // a late report about anything that is there
				for c := range stored {
					unused, err := r.AddValidatedChunks(ctx, []ChunkCopy{c})
					check(err)
					remove(unused)
					break
				}
			case 2, 3: // a move writes a copy
				if m != nil {
					to := []string{"a", "b"}[rnd.IntN(2)]
					if to != m.StorageBackend {
						started, err := r.StartCopies(ctx, []ChunkCopy{m.Copy(id)}, to)
						check(err)
						for _, c := range started {
							stored[c], known = true, append(known, c)
						}
					}
				}
			case 4, 5: // one that may have been given up, or be there for long
				for _, c := range known {
					if stored[c] {
						_, err := r.SwitchCopies(ctx, []ChunkCopy{c})
						check(err)
					}
				}
			case 6: // cleaning up
				if m != nil && m.Second != (SecondCopy{}) {
					c := []ChunkCopy{m.Second.Copy(id)}
					if !m.Second.Old {
						var err error
						c, err = r.StopCopies(ctx, c)
						check(err)
					}
					remove(c)
					check(r.ForgetSecondCopies(ctx, c))
				}
			case 7: // chunkgc begins
				if m != nil {
					var err error
					marked, err = r.MarkUnusedChunks(ctx, map[ChunkID]*ChunkMetadata{id: m})
					check(err)
					remove(marked)
				}
			case 8: // and ends
				check(r.RemoveMarkedChunks(ctx, marked))
			}
			m := record()
			if m != nil && m.State == ChunkStateValidated && !stored[m.Copy(id)] {
				t.Fatalf("seed %d: the chunk is lost: %+v, stored %v", seed, m, stored)
			}
			for c := range stored {
				if m == nil || !slices.Contains(m.Copies(id), c) {
					t.Fatalf("seed %d: %v is stored, and nobody knows: %+v", seed, c, m)
				}
			}
		}
		r.checkIndex(t)
	}
}
