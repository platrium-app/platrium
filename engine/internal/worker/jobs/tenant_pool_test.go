package jobs

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/fsops"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/storage"
)

// pooled is a server with a disk in the default pool, and a bucket in another one.
type pooled struct {
	*moving
	pool string
}

func newPooled(t *testing.T, chunks int) *pooled {
	t.Helper()
	p := &pooled{moving: newMoving(t, chunks)}
	p.pool = p.DB.StoragePool.Create().SetName("Buckets").SaveX(t.Context()).ID
	p.do(t, p.b.SetEnabled(t.Context(), p.to, false))
	p.do(t, p.b.SetPool(t.Context(), p.to, p.pool))
	p.do(t, p.b.SetEnabled(t.Context(), p.to, true))
	p.look(t, p.to)
	return p
}

func (p *pooled) do(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (p *pooled) assign(ctx context.Context, pool string) error {
	err := p.DB.WithTx(ctx, func(tx *ent.Tx) error { return p.b.SetTenantPool(ctx, tx, "org", pool) })
	if err == nil {
		p.b.TenantPoolSet(ctx, "org")
	}
	return err
}

// untilDone waits until all files of the tenant moved. Links to a bucket may still be used then.
func (p *pooled) untilDone(t *testing.T) storage.TenantStatus {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		all, err := p.b.Tenants(t.Context())
		p.do(t, err)
		if len(all) == 1 && (all[0].Move.State == storage.MoveDone || all[0].Move.WaitsUntil != nil) {
			return all[0]
		}
		if time.Now().After(deadline) {
			t.Fatalf("the files of the tenant still move: %+v", all[0].Move)
		}
	}
}

// in counts the chunks of an owner in a backend.
func (p *pooled) in(t *testing.T, id, owner string) int {
	t.Helper()
	ids, _, err := p.Chunks.ListIn(t.Context(), id, owner, "", 10_000)
	p.do(t, err)
	return len(ids)
}

func TestATenantMovesToAnotherPoolAndBack(t *testing.T) {
	p, ctx := newPooled(t, 250), t.Context()
	disk := p.look(t, "default")
	for i := range 5 { // the same bytes as the tenant has
		putChunkOf(t, "other", disk, "default", fmt.Appendf(nil, "chunk %d", i))
	}

	p.do(t, p.assign(ctx, p.pool))
	got := p.untilDone(t)
	if got.Pool != p.pool || got.Move.To != p.pool || got.Move.Moved != 250 || got.Move.Progress != 1 || len(got.Move.Unreadable) != 0 {
		t.Errorf("done: %+v, %+v", got, got.Move)
	}
	if here, there, others := p.in(t, "default", "org"), p.in(t, p.to, "org"), p.in(t, "default", "other"); here != 0 || there != 250 || others != 5 {
		t.Errorf("%d chunks stayed, %d moved, and %d of the other tenant are still there", here, there, others)
	}
	p.do(t, p.readAll(ctx))

	// New files follow the pool, and nobody else's.
	urls, err := p.Storage.GenerateChunkUploadURLs(ctx, map[fsops.ChunkID]int64{chunkOf(hashN(1)): 1, {Hash: hashN(1), Owner: "other"}: 1, {Hash: hashN(1), Owner: fsops.SharedChunks}: 1})
	p.do(t, err)
	for id, u := range urls {
		if bucket := len(u.Headers) > 0; bucket != (id.Owner == "org") {
			t.Errorf("the owner %s uploads to %s", id.Owner, u.URL)
		}
	}

	// An upload to the disk that ends only now follows by itself.
	late := []byte("late")
	putChunk(t, disk, "default", late)
	p.data[hashOf(late)] = late
	for deadline := time.Now().Add(20 * time.Second); p.in(t, p.to, "org") != 251; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a late upload stays in the old pool")
		}
		p.look(t, "default")
	}
	p.untilDone(t)

	p.do(t, p.assign(ctx, storage.DefaultPool))
	if got := p.untilDone(t); got.Pool != storage.DefaultPool || p.in(t, "default", "org") != 251 || p.in(t, p.to, "") != 0 {
		t.Errorf("back: %+v, %+v", got, got.Move)
	}
	p.do(t, p.readAll(ctx))
}

// Somebody chooses another pool while files still move.
func TestATenantTurnsBackHalfway(t *testing.T) {
	p, ctx := newPooled(t, 250), t.Context()
	p.cloud.WritesTake = 20 * time.Millisecond
	p.do(t, p.assign(ctx, p.pool))
	for p.in(t, p.to, "org") < 20 {
		time.Sleep(5 * time.Millisecond)
	}
	if err := p.assign(ctx, p.pool); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("the same pool again: %v", err)
	}
	if err := p.b.Move(ctx, "default", p.to); !errors.Is(err, apperr.ErrInvalid) {
		t.Errorf("files moved to a backend in another pool: %v", err)
	}
	p.do(t, p.assign(ctx, storage.DefaultPool))
	for deadline := time.Now().Add(30 * time.Second); p.in(t, p.to, "") != 0 || p.in(t, "default", "org") != 250; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d chunks are in the bucket, %d on the disk", p.in(t, p.to, ""), p.in(t, "default", "org"))
		}
		p.look(t, "default") // which asks for the next run
	}
	p.do(t, p.readAll(ctx))
}

// What was uploaded while tenants shared chunks gets copies of its own.
func TestATenantGetsItsOwnCopiesOfSharedChunks(t *testing.T) {
	p, ctx := newPooled(t, 3), t.Context()
	p.do(t, p.DB.Cluster.Create().SetSlot(1).SetState("ready").SetDeploymentType("standalone").SetKeyFingerprint("k").SetSharesChunks(true).Exec(ctx))
	disk := p.look(t, "default")
	var hashes []string
	for i := range 130 {
		data := fmt.Appendf(nil, "shared %d", i)
		putChunkOf(t, fsops.SharedChunks, disk, "default", data)
		p.data[hashOf(data)] = data
		hashes = append(hashes, hashOf(data))
	}
	missing := hashN(7)
	large, small, broken := p.file(t, hashes...), p.file(t, hashes[3], hashes[4]), p.file(t, hashes[5], missing)
	p.do(t, p.DB.Cluster.Update().SetSharesChunks(false).Exec(ctx))

	p.do(t, p.assign(ctx, p.pool))
	got := p.untilDone(t)
	if want := []string{missing + ":" + fsops.SharedChunks}; !slices.Equal(got.Move.Unreadable, want) {
		t.Errorf("unreadable: %v, want %v", got.Move.Unreadable, want)
	}
	for id, owner := range map[string]string{large: "org", small: "org", broken: fsops.SharedChunks} {
		item := p.DB.DriveItem.GetX(ctx, id)
		ref, err := fsops.ParseManifestRef(p.DB.FileVersion.GetX(ctx, *item.CurrentVersionID).Manifest)
		p.do(t, err)
		if ref.Owner() != owner {
			t.Errorf("%s has chunks of %s, want %s", id, ref.Owner(), owner)
		}
		if id != large {
			continue
		}
		chunks, err := p.Manifests.Chunks(ctx, ref, 0, 200)
		if p.do(t, err); len(chunks) != 130 || chunks[129] != chunkOf(hashes[129]) {
			t.Errorf("the file has %d chunks", len(chunks))
		}
	}
	if here, there, shared := p.in(t, "default", "org"), p.in(t, p.to, "org"), p.in(t, "default", fsops.SharedChunks); here != 0 || there != 133 || shared != 130 {
		t.Errorf("%d chunks stayed, %d are in the pool, and %d are shared", here, there, shared)
	}
	p.do(t, p.readAll(ctx))
}

func TestPoolsThatAreUsed(t *testing.T) {
	p, ctx := newPooled(t, 1), t.Context()
	refused := func(what string, err error) {
		t.Helper()
		if !errors.Is(err, apperr.ErrConflict) && !errors.Is(err, apperr.ErrInvalid) && !errors.Is(err, apperr.ErrNotFound) {
			t.Errorf("%s: %v", what, err)
		}
	}
	refused("a backend with files changed its pool", p.b.SetPool(ctx, "default", p.pool))
	refused("a pool that isn't there", p.b.SetPool(ctx, p.to, "nothing"))
	empty := p.DB.StoragePool.Create().SetName("Empty").SaveX(ctx).ID
	refused("a pool without storage", p.assign(ctx, empty))
	refused("the pool that it has", p.assign(ctx, storage.DefaultPool))
	refused("the last storage of the default pool was disabled", p.b.SetEnabled(ctx, "default", false))
	p.do(t, p.assign(ctx, p.pool))
	p.untilDone(t)
	refused("the last storage of a pool that is used was disabled", p.b.SetEnabled(ctx, p.to, false))
	if err := p.DB.StoragePool.DeleteOneID(p.pool).Exec(ctx); err == nil {
		t.Error("a pool with storage was deleted")
	}

	// Nothing else takes its files if its storage is gone.
	p.do(t, p.DB.StorageBackend.UpdateOneID(p.to).SetState(string(storage.StateUnreachable)).Exec(ctx))
	p.look(t, "default")
	if err := p.Storage.TakesUploads(ctx, "org"); !errors.Is(err, storage.ErrNoStorage) {
		t.Errorf("uploads of the tenant: %v", err)
	}
	p.do(t, p.Storage.TakesUploads(ctx, "other"))
}
