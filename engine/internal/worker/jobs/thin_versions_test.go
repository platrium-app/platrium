package jobs

import (
	"context"
	"testing"
	"time"

	"platrium/internal/fstransfer/transfertest"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/worker"
)

// Saving a file requests the job, and the job deletes what is too close together.
func TestSavingThinsVersions(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	e := newEnv(t)
	jobs, err := worker.NewJobController(e.DB, e.queues, []worker.Group{{Name: "maintenance", Limit: 1, Jobs: []worker.Handler{worker.Handle(&ThinVersions{FSOps: e.FSOps}, worker.Batch(thinBatch))}}})
	if err != nil {
		t.Fatal(err)
	}
	e.FSOps.VersionAdded = func(ctx context.Context, fileID string) {
		if err := jobs.Request(ctx, ThinVersionsArgs{FileID: fileID}); err != nil {
			t.Error(err)
		}
	}
	id := e.file(t, hashN(1))
	first := e.DB.FileVersion.Query().Where(fileversion.FileID(id)).OnlyX(ctx)
	hour := time.Now().UTC().Truncate(time.Hour).Add(-5 * time.Hour)
	for i := range 3 {
		if err := e.DB.FileVersion.Create().SetTenantID(e.user.TenantID).SetFileID(id).SetSize(1).SetMimeType("x").
			SetChunkCount(1).SetManifest(first.Manifest).SetCreatedAt(hour.Add(time.Duration(i) * time.Minute)).
			Exec(db.Unguarded(ctx)); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 3 {
		if _, err := transfertest.CommitVersion(ctx, e.tr, transfertest.VersionParams{
			Actor: e.user, FileID: id, Size: 1, MimeType: "x", HexHashes: []string{hashN(10 + i)}, Force: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); worker.New(jobs).Run(ctx) }()
	defer func() { stop(); <-done }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		n := e.DB.FileVersion.Query().Where(fileversion.FileID(id)).CountX(ctx)
		if n == 5 { // the first, one of the three old ones, and the three saves
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d versions left", n)
		}
	}
}
