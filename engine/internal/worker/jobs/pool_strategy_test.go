package jobs

import (
	"errors"
	"testing"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/fsops"
	"platrium/internal/infra/storage"
)

// uploads asks where the chunks of a new file go, and counts those for the disk and the bucket.
func (m *moving) uploads(t *testing.T, chunks int) (disk, bucket int) {
	t.Helper()
	sizes := map[fsops.ChunkID]int64{}
	for i := range chunks {
		sizes[chunkOf(hashN(i))] = 1
	}
	urls, err := m.Storage.GenerateChunkUploadURLs(t.Context(), sizes)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range urls {
		if len(u.Headers) > 0 {
			bucket++
		} else {
			disk++
		}
	}
	if disk+bucket != chunks {
		t.Fatalf("%d of %d chunks can be uploaded", disk+bucket, chunks)
	}
	return disk, bucket
}

func (m *moving) strategy(t *testing.T, pool string, to storage.Strategy) {
	t.Helper()
	if got, err := m.b.SetStrategy(t.Context(), pool, to); err != nil || got.ID != pool || got.Strategy != to {
		t.Fatalf("got %+v, %v", got, err)
	}
	m.look(t, "default")
}

func TestStorageFillsInOrder(t *testing.T) {
	m := newMoving(t, 3)
	time.Sleep(50 * time.Millisecond) // the check that the server starts with is over
	if disk, bucket := m.uploads(t, 20); disk != 20 || bucket != 0 {
		t.Errorf("%d go to the disk and %d to the bucket", disk, bucket)
	}
	m.full.Store(true)
	m.check(t, storage.StateFull)
	m.look(t, "default")
	if disk, bucket := m.uploads(t, 20); disk != 0 || bucket != 20 {
		t.Errorf("%d go to the full disk and %d to the bucket", disk, bucket)
	}
	if err := m.readAll(t.Context()); err != nil {
		t.Errorf("the files on a full disk: %v", err)
	}
	m.full.Store(false)
	m.check(t, storage.StateConnected)
	m.look(t, "default")
	if disk, bucket := m.uploads(t, 20); disk != 20 || bucket != 0 {
		t.Errorf("%d go to the disk that has room again and %d to the bucket", disk, bucket)
	}

	// Moving its files is how to make room.
	m.full.Store(true)
	m.check(t, storage.StateFull)
	if err := m.b.Move(t.Context(), "default", m.to); err != nil {
		t.Fatal(err)
	}
	m.allIn(t, m.to)
}

func TestStorageTakesTurns(t *testing.T) {
	m := newMoving(t, 0)
	m.strategy(t, storage.DefaultPool, storage.RoundRobin)
	if disk, bucket := m.uploads(t, 100); disk != 50 || bucket != 50 {
		t.Errorf("%d go to the disk and %d to the bucket", disk, bucket)
	}
	// Also for files with one chunk.
	var disk, bucket int
	for range 200 {
		d, b := m.uploads(t, 1)
		disk, bucket = disk+d, bucket+b
	}
	if disk < 50 || bucket < 50 {
		t.Errorf("%d small files go to the disk and %d to the bucket", disk, bucket)
	}

	if err := m.b.SetEnabled(t.Context(), m.to, false); err != nil {
		t.Fatal(err)
	}
	m.look(t, "default")
	if disk, bucket := m.uploads(t, 20); disk != 20 || bucket != 0 {
		t.Errorf("%d go to the disk and %d to the bucket that is disabled", disk, bucket)
	}

	m.strategy(t, storage.DefaultPool, storage.Fill)
	pools, err := m.b.Pools(t.Context())
	if err != nil || len(pools) != 1 || pools[0].Strategy != storage.Fill {
		t.Errorf("got %+v, %v", pools, err)
	}
	if _, err := m.b.SetStrategy(t.Context(), "nothing", storage.Fill); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("a pool that isn't there: %v", err)
	}
}

func TestATenantMovesToAPoolThatTakesTurns(t *testing.T) {
	p, ctx := newPooled(t, 250), t.Context()
	more := s3Values()
	more["bucket"] = "more-files"
	second, err := p.b.Add(ctx, storage.Added{Type: storage.S3Type, Settings: more})
	p.do(t, err)
	p.until(t, second, "connected", in(storage.StateConnected))
	p.do(t, p.b.SetEnabled(ctx, second, false))
	p.do(t, p.b.SetPool(ctx, second, p.pool))
	p.do(t, p.b.SetEnabled(ctx, second, true))
	p.strategy(t, p.pool, storage.RoundRobin)

	p.do(t, p.assign(ctx, p.pool))
	p.untilDone(t)
	if here, there := p.in(t, "default", "org"), p.in(t, p.to, "org")+p.in(t, second, "org"); here != 0 || there != 250 {
		t.Errorf("%d chunks stayed and %d moved", here, there)
	}
	p.do(t, p.readAll(ctx))
	if disk, bucket := p.uploads(t, 20); disk != 0 || bucket != 20 {
		t.Errorf("%d of its new chunks go to the default pool", disk)
	}
}
