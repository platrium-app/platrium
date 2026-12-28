package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"platrium/internal/authz"
	"platrium/internal/authz/sqlauthz"
	"platrium/internal/connectors/awscloud"
	"platrium/internal/connectors/awscloud/awstest"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer"
	"platrium/internal/fstransfer/transfertest"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/kvstore"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/storage/storagetest"
	"platrium/internal/secrets"
	"platrium/internal/worker"
)

// The name of a job is what its messages and its row in the database are called.
func TestNames(t *testing.T) {
	var names []string
	for _, g := range All(Deps{}) {
		for _, h := range g.Jobs {
			names = append(names, h.Name())
		}
	}
	// Refuses names that are taken or can't name a queue.
	if _, err := worker.NewJobController(nil, nil, All(Deps{})); err != nil {
		t.Error(err)
	}

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		name := strings.TrimSuffix(file, ".go")
		if name == "jobs" || strings.HasSuffix(name, "_test") {
			continue
		}
		if !slices.Contains(names, name) {
			t.Errorf("%s: no job in All is called %s", file, name)
		}
		names = slices.DeleteFunc(names, func(n string) bool { return n == name })
	}
	for _, name := range names {
		t.Errorf("the job %s has no file %s.go", name, name)
	}
}

type env struct {
	Deps
	kv kvstore.KVStore
	// chunkKV and backend are what the chunks go through, where tests get in between.
	chunkKV *hookedKV
	backend *hookedBackend
	queues  *queue.Controller
	events  storagetest.EventQueues
	cloud   *awstest.Cloud
	jobs    *worker.JobController // has no jobs that run at set times
	tr      *fstransfer.Transfers
	user    authz.Principal
	drive   string
	disk    string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := t.Context()
	kv, err := kvstore.NewInMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kv.Close() })
	d := dbtest.New(t)
	az := sqlauthz.New(d)
	chunkKV := &hookedKV{KVStore: kv}
	e := &env{kv: kv, chunkKV: chunkKV, disk: t.TempDir(), Deps: Deps{DB: d, Manifests: fsops.NewManifestStore(kv), Chunks: fsops.NewChunkStore(chunkKV)}}
	e.FSOps = fsops.NewFSOps(d, e.Manifests, az)
	e.FSOps.ChunkStore = e.Chunks
	e.tr = fstransfer.New(d, e.Manifests, az, e.FSOps)
	e.events, e.cloud = storagetest.NewEventQueues(), awstest.New(t, "files", "more-files")
	backends := queue.Config{Broker: "memory"}.Backends(false)
	backends.Drivers["bucket"] = e.events
	backends.Drivers[queue.SQS] = queue.SQSDriver{Account: awscloud.Account{Endpoint: e.cloud.URL}}
	queues, err := queue.NewController(ctx, d, secrets.New("test"), "c1", backends)
	if err != nil {
		t.Fatal(err)
	}
	e.queues = queues
	e.Storage = storage.NewManager(e.Chunks, queues)
	untimed := slices.DeleteFunc(All(e.Deps), func(g worker.Group) bool { return g.Name != storage.EventsGroup })
	if e.jobs, err = worker.NewJobController(d, queues, untimed); err != nil {
		t.Fatal(err)
	}
	disks := storage.AttachedFS{Store: storage.NewAttachedFSStore(kv), Queues: queues, AppURL: "http://localhost:3000", Disks: storagetest.Disks{}, Keys: secrets.New("k")}
	e.backend = &hookedBackend{Backend: disks.Backend("disk", storage.AttachedFSConfig{MountPath: e.disk})}
	if err := e.Storage.StartBackend(ctx, storage.AttachedFSType, "disk", e.backend); err != nil {
		t.Fatal(err)
	}
	e.Storage.UploadTo(map[string][]string{"": {"disk"}})

	var tenantID, userID string
	err = d.WithTx(ctx, func(tx *ent.Tx) error {
		tn, err := tx.Tenant.Create().SetID("org").SetAlias("a").SetName("a").Save(ctx)
		if err != nil {
			return err
		}
		idp, err := tx.IdpProvider.Create().SetTenantID(tn.ID).SetType("LOCAL").SetName("local").Save(ctx)
		if err != nil {
			return err
		}
		u, err := tx.User.Create().SetTenantID(tn.ID).SetIdpID(idp.ID).SetExternalID("a").SetEmail("a@x.com").SetDisplayName("a").Save(ctx)
		if err != nil {
			return err
		}
		drive, err := e.FSOps.CreateDriveTx(ctx, tx, fsops.CreateDriveParams{
			TenantID: tn.ID, OwnerID: u.ID, Name: "My Drive", Type: fsops.DriveTypePrivate,
		})
		if err != nil {
			return err
		}
		tenantID, userID, e.drive = tn.ID, u.ID, drive.ID
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if e.user, err = az.Principal(ctx, tenantID, userID); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) file(t *testing.T, hashes ...string) string {
	t.Helper()
	id, err := transfertest.CreateFile(t.Context(), e.tr, transfertest.FileParams{
		Actor: e.user, ParentID: e.drive, Name: "f", Size: int64(len(hashes)-1)*fsops.ChunkSize + 1, MimeType: "text/plain", HexHashes: hashes,
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// trash deletes a file and ends its time in the trash that long ago.
func (e *env) trash(t *testing.T, id string, ago time.Duration) {
	t.Helper()
	if _, err := e.FSOps.TrashItem(t.Context(), e.user, id); err != nil {
		t.Fatal(err)
	}
	if err := e.DB.DriveItem.UpdateOneID(id).SetTrashedAt(time.Now().UTC().Add(-e.FSOps.TrashRetention - ago)).Exec(db.Unguarded(t.Context())); err != nil {
		t.Fatal(err)
	}
}

func (e *env) exists(t *testing.T, id string) bool {
	t.Helper()
	_, err := e.DB.DriveItem.Get(t.Context(), id)
	if err != nil && !ent.IsNotFound(err) {
		t.Fatal(err)
	}
	return err == nil
}

func TestPurgeExpiredTrash(t *testing.T) {
	e := newEnv(t)
	kept, waiting, justDue, due := e.file(t, hashN(1)), e.file(t, hashN(2)), e.file(t, hashN(3)), e.file(t, hashN(4))
	e.trash(t, waiting, -time.Hour)
	e.trash(t, justDue, time.Minute)
	e.trash(t, due, time.Hour)

	job := &PurgeExpiredTrash{FSOps: e.FSOps}
	for range 2 { // a second run finds nothing to do
		if _, err := job.Run(t.Context(), PurgeExpiredTrashArgs{}); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]bool{kept: true, waiting: true, justDue: false, due: false} {
		if got := e.exists(t, id); got != want {
			t.Errorf("%s: exists %v, want %v", id, got, want)
		}
	}
}

// chunkOf is a chunk of the only organization there is.
func chunkOf(hash string) fsops.ChunkID { return fsops.ChunkID{Hash: hash, Owner: "org"} }

func hashN(n int) string {
	sum := sha256.Sum256(fmt.Append(nil, n))
	return hex.EncodeToString(sum[:])
}

// chunk stores a chunk of that many bytes, last used some days ago.
func (e *env) chunk(t *testing.T, hash string, size int, daysAgo int) {
	t.Helper()
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -daysAgo)
	meta := &fsops.ChunkMetadata{State: fsops.ChunkStateValidated, WriteID: "w", StorageBackend: "disk", LastReferencedDay: day.Unix()}
	raw, err := meta.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	err = e.kv.WriteTx(t.Context(), func(tx kvstore.Tx) error {
		return tx.Set(kvstore.Key{Namespace: kvstore.NSChunkMetadata, ID: chunkOf(hash).String()}, raw)
	})
	if err != nil {
		t.Fatal(err)
	}
	if size == 0 {
		return // recorded, but not on the disk
	}
	path := e.path(meta.Copy(chunkOf(hash)))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Before there is any file, every chunk is unused.
func TestChunkGCWithoutFiles(t *testing.T) {
	e := newEnv(t)
	e.chunk(t, hashN(1), 10, 30)
	e.chunk(t, hashN(2), 10, 0) // too recent
	got, err := e.gc().collect(t.Context(), time.Now(), true)
	if want := (chunkReport{Chunks: 2, Unused: chunkTotal{1, 10}, Recent: chunkTotal{1, 10}}); err != nil || got != want {
		t.Errorf("%+v, %v, want %+v", got, err, want)
	}
}

func TestChunkGC(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	job := e.gc()
	expect := func(what string, want chunkReport) {
		t.Helper()
		got, err := job.collect(ctx, time.Now(), true)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if got != want {
			t.Errorf("%s: %+v, want %+v", what, got, want)
		}
	}
	expect("nothing stored", chunkReport{})

	// More chunks than a page has, in a manifest of several pages.
	big := make([]string, 2100)
	for i := range big {
		big[i] = hashN(1000 + i)
		e.chunk(t, big[i], 0, 30)
	}
	e.file(t, big...)
	e.chunk(t, hashN(1), 10, 30)
	e.file(t, hashN(1))
	n := len(big) + 1
	expect("all in use", chunkReport{Chunks: n})

	e.chunk(t, hashN(2), 100, 30)
	e.chunk(t, hashN(3), 1000, 5)
	e.chunk(t, hashN(4), 0, 30)     // its file is missing on the disk
	e.chunk(t, hashN(5), 10_000, 3) // too recent
	e.chunk(t, hashN(6), 10_000, 0)
	n += 5
	unused, recent := chunkTotal{3, 1100}, chunkTotal{2, 20_000}
	expect("some unused", chunkReport{Chunks: n, Unused: unused, Recent: recent})

	// In the trash, a file still uses its chunks. Purged, it does for a while.
	e.chunk(t, hashN(7), 7, 30)
	id := e.file(t, hashN(7))
	n++
	e.trash(t, id, time.Hour)
	expect("in the trash", chunkReport{Chunks: n, Unused: unused, Recent: recent})
	if _, err := (&PurgeExpiredTrash{FSOps: e.FSOps}).Run(ctx, PurgeExpiredTrashArgs{}); err != nil {
		t.Fatal(err)
	}
	expect("just purged", chunkReport{Chunks: n, Unused: unused, Recent: chunkTotal{3, 20_007}})

	// A current file uses a chunk, whatever was purged with it and however recent.
	e.trash(t, e.file(t, hashN(1)), time.Hour)
	e.file(t, hashN(5))
	if _, err := (&PurgeExpiredTrash{FSOps: e.FSOps}).Run(ctx, PurgeExpiredTrashArgs{}); err != nil {
		t.Fatal(err)
	}
	expect("shared with a purged file", chunkReport{Chunks: n, Unused: unused, Recent: chunkTotal{2, 10_007}})
	later, err := job.collect(ctx, time.Now().Add(4*24*time.Hour), true)
	if err != nil {
		t.Fatal(err)
	}
	if want := (chunkReport{Chunks: n, Unused: chunkTotal{5, 11_107}}); later != want {
		t.Errorf("days after the purge: %+v, want %+v", later, want)
	}

	// Without a manifest, the chunks of a file would look unused.
	err = e.kv.WriteTx(ctx, func(tx kvstore.Tx) error {
		v := e.DB.FileVersion.Query().Where(fileversion.ManifestIDNotNil()).OnlyX(ctx)
		return tx.Delete(kvstore.Key{Namespace: kvstore.NSManifest, ID: *v.ManifestID + ":3"})
	})
	if err != nil {
		t.Fatal(err)
	}
	before := e.records(t)
	if got, err := job.collect(ctx, time.Now(), false); err == nil || !strings.Contains(err.Error(), "missing") || got != (chunkReport{}) {
		t.Errorf("with a missing manifest: %+v, %v", got, err)
	}
	if after := e.records(t); !maps.Equal(before, after) || !e.stored(t, hashN(2)) {
		t.Error("nothing may be touched when a manifest can't be read")
	}
}
