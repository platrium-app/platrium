package jobs

import (
	"testing"

	"platrium/internal/fsops"
	"platrium/internal/fstransfer"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/kvstore"
	"platrium/internal/infra/storage"
)

// arrive has storage report chunks, as the worker does it.
func (e *env) arrive(t *testing.T, hashes ...string) {
	t.Helper()
	var args []storage.StorageEventArgs
	for _, h := range hashes {
		c := fsops.ChunkCopy{ChunkID: chunkOf(h), WriteID: "w", BackendID: "disk"}
		args = append(args, storage.StorageEventArgs{Backend: "disk", Path: storage.ChunkPath(c)})
	}
	if err := (&StorageEvents{Chunks: e.Chunks, FSOps: e.FSOps, Storage: e.Storage}).RunBatch(t.Context(), args); err != nil {
		t.Fatal(err)
	}
}

// processing also checks that a listing and the file itself agree.
func (e *env) processing(t *testing.T, id string) bool {
	t.Helper()
	file, err := e.FSOps.GetFile(t.Context(), e.user, id)
	if err != nil {
		t.Fatal(err)
	}
	item, err := e.FSOps.GetItem(t.Context(), e.user, id)
	if err != nil {
		t.Fatal(err)
	}
	if file.Processing != item.Processing {
		t.Errorf("the file says %v, and its item %v", file.Processing, item.Processing)
	}
	return file.Processing
}

func TestAFileIsProcessingUntilAllOfItArrived(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	a, b, c := hashN(1), hashN(2), hashN(3)
	e.arrive(t, b)
	id := e.file(t, a, b, c)
	if !e.processing(t, id) {
		t.Fatal("two chunks haven't arrived")
	}
	copied, err := e.FSOps.CopyFile(ctx, e.user, id, "", e.drive, "copy")
	if err != nil {
		t.Fatal(err)
	}
	before, err := e.FSOps.GetItem(ctx, e.user, id)
	if err != nil {
		t.Fatal(err)
	}

	e.arrive(t, c)
	if !e.processing(t, id) || !e.processing(t, copied.ID) {
		t.Error("the first chunk is still missing")
	}
	generation := func() int64 {
		d, err := e.DB.Drive.Get(ctx, e.drive)
		if err != nil {
			t.Fatal(err)
		}
		return d.Generation
	}
	was := generation()
	for range 2 { // a report may come twice
		e.arrive(t, a)
		if e.processing(t, id) || e.processing(t, copied.ID) {
			t.Error("all chunks have arrived")
		}
	}
	if now := generation(); now != was+2 {
		t.Errorf("clients were told %d times about two files", now-was)
	}
	after, err := e.FSOps.GetItem(ctx, e.user, id)
	if err != nil || !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Errorf("the file looks as if somebody had changed it: %v", err)
	}
	if e.processing(t, e.file(t, a, b)) {
		t.Error("all chunks of the new file were there before")
	}
}

// A chunk may be confirmed right between looking for it and saving the file.
func TestAChunkThatArrivesDuringTheCommit(t *testing.T) {
	e := newEnv(t)
	a := hashN(1)
	looked := false
	e.chunkKV.afterRead = func() {
		if !looked {
			looked = true
			e.arrive(t, a)
		}
	}
	if e.processing(t, e.file(t, a)) {
		t.Error("nobody will ever say that the chunk arrived again")
	}
	if !looked {
		t.Error("the commit didn't look at the chunk")
	}
}

// An older version that still waits doesn't hold up the current one.
func TestOnlyTheCurrentVersionCounts(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	e.arrive(t, hashN(1))
	id := e.file(t, hashN(2))
	if !e.processing(t, id) {
		t.Fatal("its chunk hasn't arrived")
	}
	res, err := e.tr.CommitUploads(ctx, e.user, []fstransfer.UploadCommit{{HexHashes: []string{hashN(1)}, Claims: fstransfer.UploadClaims{
		TenantID: e.user.TenantID, UserID: e.user.UserID, Action: fstransfer.ActionNewVersion, FileID: id, VersionID: "v2", Size: 1, MimeType: "x", Force: true, ChunkOwner: "org",
	}}})
	if err != nil || res[0].Err != nil {
		t.Fatal(err, res[0].Err)
	}
	if e.processing(t, id) {
		t.Error("the current version has all of its chunks")
	}
	waiting := func() int { return e.DB.FileVersion.Query().Where(fileversion.WaitsForNotNil()).CountX(ctx) }
	if waiting() != 1 {
		t.Error("the older version waits for its chunk")
	}
	e.arrive(t, hashN(2))
	if waiting() != 0 || e.processing(t, id) {
		t.Error("nothing waits any more")
	}
}

// Chunks often arrive from the end of a file to its start. What was looked at once isn't
// looked at again.
func TestTheSearchGoesOnWhereItStopped(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	a, b, c, d := hashN(1), hashN(2), hashN(3), hashN(4)
	id := e.file(t, a, b, a, c, d) // one chunk is in it twice
	awaits := func(fileID string, hash string, index int) {
		t.Helper()
		v, err := e.DB.FileVersion.Query().Where(fileversion.FileID(fileID)).Only(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if hash == "" {
			if v.WaitsFor != nil || v.WaitsForIndex != nil {
				t.Errorf("it still waits for %v at %v", v.WaitsFor, v.WaitsForIndex)
			}
			return
		}
		if v.WaitsFor == nil || v.WaitsForIndex == nil || *v.WaitsFor != hash || *v.WaitsForIndex != index {
			t.Errorf("it waits for %v at %v, want chunk %d", v.WaitsFor, v.WaitsForIndex, index)
		}
	}
	awaits(id, d, 4)
	e.arrive(t, d)
	awaits(id, c, 3)
	copied, err := e.FSOps.CopyFile(ctx, e.user, id, "", e.drive, "copy")
	if err != nil {
		t.Fatal(err)
	}
	awaits(copied.ID, c, 3)

	// Nobody asks for the last chunk any more, so it isn't missed.
	if err := e.chunkKV.WriteTx(ctx, func(tx kvstore.Tx) error {
		return tx.Delete(kvstore.Key{Namespace: kvstore.NSChunkMetadata, ID: d})
	}); err != nil {
		t.Fatal(err)
	}
	e.arrive(t, c)
	awaits(id, a, 2)
	e.arrive(t, a)
	for _, f := range []string{id, copied.ID} {
		awaits(f, b, 1)
	}
	e.arrive(t, b)
	for _, f := range []string{id, copied.ID} {
		awaits(f, "", 0)
		if e.processing(t, f) {
			t.Error("all chunks have arrived")
		}
	}
}

// The same bytes may be on their way for several owners. Each file waits for its own.
func TestAChunkOfAnotherOwnerFinishesNoFile(t *testing.T) {
	e := newEnv(t)
	id := e.file(t, hashN(1))
	other := fsops.ChunkCopy{ChunkID: fsops.ChunkID{Hash: hashN(1), Owner: "other"}, WriteID: "w", BackendID: "disk"}
	args := []storage.StorageEventArgs{{Backend: "disk", Path: storage.ChunkPath(other)}}
	if err := (&StorageEvents{Chunks: e.Chunks, FSOps: e.FSOps, Storage: e.Storage}).RunBatch(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	if !e.processing(t, id) {
		t.Error("the chunk of another owner finished the file")
	}
	e.arrive(t, hashN(1))
	if e.processing(t, id) {
		t.Error("it still waits for its own chunk")
	}
}
