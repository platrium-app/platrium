package jobs

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/apperr"
	"platrium/internal/fsops"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/storage/storagetest"
)

// addBucket starts a bucket, as an administrator would by adding one.
func (e *env) addBucket(t *testing.T, id string) *storagetest.Bucket {
	t.Helper()
	b := storagetest.NewBucket(t, id, e.events)
	if err := e.Storage.StartBackend(t.Context(), "bucket", id, b); err != nil {
		t.Fatal(err)
	}
	if err := e.queues.Register(t.Context(), b.EventQueue()); err != nil {
		t.Fatal(err)
	}
	return b
}

// putChunk uploads a chunk to a bucket, without the engine.
func putChunk(t *testing.T, b storage.Backend, id string, data []byte) fsops.ChunkCopy {
	t.Helper()
	return putChunkOf(t, "org", b, id, data)
}

func putChunkOf(t *testing.T, owner string, b storage.Backend, id string, data []byte) fsops.ChunkCopy {
	t.Helper()
	c := fsops.ChunkCopy{ChunkID: fsops.ChunkID{Hash: hashOf(data), Owner: owner}, WriteID: nanoid.Must(), BackendID: id}
	urls, err := b.GenerateChunkUploadURLs(t.Context(), map[fsops.ChunkID]storage.ChunkUploadInfo{
		c.ChunkID: {WriteID: c.WriteID, Path: storage.ChunkPath(c), Size: int64(len(data))},
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, urls[c.ChunkID].URL, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range urls[c.ChunkID].Headers {
		req.Header.Set(name, value)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("the upload was answered with %d", res.StatusCode)
	}
	return c
}

func (e *env) recorded(t *testing.T, c fsops.ChunkCopy) bool {
	t.Helper()
	got, err := e.Chunks.GetChunks(t.Context(), []fsops.ChunkID{c.ChunkID})
	if err != nil {
		t.Fatal(err)
	}
	m := got[c.ChunkID]
	return m != nil && m.State == fsops.ChunkStateValidated && m.Copy(c.ChunkID) == c
}

func (e *env) waitRecorded(t *testing.T, c fsops.ChunkCopy) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !e.recorded(t, c); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%+v was never recorded", c)
		}
	}
}

// This is what adding a bucket does. Its event queue has another driver than
// our own queues, and messages in another format, and the worker is running already.
func TestABucketAddedWhileTheWorkerRuns(t *testing.T) {
	e := newEnv(t)
	e.work(t)
	if err := e.upload(t.Context(), []byte("on the disk")); err != nil {
		t.Fatal(err)
	}

	b := e.addBucket(t, "b1")
	c := putChunk(t, b, "b1", []byte("in the bucket"))
	e.waitRecorded(t, c)
	urls, err := e.Storage.GenerateChunkDownloadURLs(t.Context(), []fsops.ChunkID{c.ChunkID})
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Get(urls[c.ChunkID].URL)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if got, _ := io.ReadAll(res.Body); string(got) != "in the bucket" {
		t.Errorf("downloaded %q", got)
	}

	// A second copy of a chunk isn't needed.
	putChunk(t, b, "b1", []byte("in the bucket"))
	for deadline := time.Now().Add(10 * time.Second); len(b.Keys()) != 1; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("left in the bucket: %q", b.Keys())
		}
	}

	// Removed, nobody reads its events any more, but they are not lost.
	if err := e.queues.Unregister(t.Context(), queue.Owner{Kind: "bucket", ID: "b1"}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // the worker is told at once
	late := putChunk(t, b, "b1", []byte("after it was removed"))
	time.Sleep(100 * time.Millisecond)
	if e.recorded(t, late) {
		t.Error("the worker still reads the events")
	}
	report := storage.EventQueue("attachedfs", "disk")
	onDisk := fsops.ChunkCopy{ChunkID: chunkOf(hashOf([]byte("still"))), WriteID: "w", BackendID: "disk"}
	path := storage.ChunkPath(onDisk)
	if err := e.queues.PublishAndWait(t.Context(), report, []byte(`{"path":"`+path+`"}`)); err != nil || !e.recorded(t, onDisk) {
		t.Errorf("the queue of the disk isn't read any more: %v", err)
	}
	e.addBucket(t, "b1") // which is a new one, with the old queue
	e.waitRecorded(t, late)
}

// What a bucket reports comes from outside. It can't name chunks of another backend
// or anything else, and nonsense doesn't hold up the rest.
func TestReportsAreOnlyData(t *testing.T) {
	e := newEnv(t)
	b := e.addBucket(t, "b1")
	e.addBucket(t, "b2")
	fake := fsops.ChunkCopy{ChunkID: chunkOf(hashOf([]byte("fake"))), WriteID: "w", BackendID: "disk"}
	path := storage.ChunkPath(fake)
	for _, err := range []error{
		b.Send([]byte("not JSON")),
		b.Send([]byte(`{"Event":"s3:TestEvent"}`)),
		b.Send([]byte(`{"backend":"disk","path":"` + path + `"}`)),
		b.Report("../../etc/passwd", "chunk/"+storage.ChunkName(fake), "", "/"+path),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	e.work(t)
	c := putChunk(t, b, "b1", []byte("real"))
	e.waitRecorded(t, c)
	if records := e.records(t); len(records) != 1 {
		t.Errorf("recorded %+v", records)
	}

	// The backend is the one the queue belongs to, whatever a message says.
	if err := b.Report(path); err != nil {
		t.Fatal(err)
	}
	fake.BackendID = "b1"
	e.waitRecorded(t, fake)
}

// An event for a backend that this process hasn't started yet waits.
func TestEventsOfAnUnknownBackendWait(t *testing.T) {
	e := newEnv(t)
	if _, err := e.Storage.ReadStorageEvent(t.Context(), queue.Owner{Kind: "bucket", ID: "b1"}, []byte(`{}`)); err == nil || errors.Is(err, apperr.ErrInvalid) {
		t.Errorf("it would be dropped: %v", err)
	}
}

// These names are what administrators see.
func TestEveryBackendHasItsQueue(t *testing.T) {
	e := newEnv(t)
	e.addBucket(t, "b1")
	list, err := e.queues.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range list {
		names = append(names, r.Name()+" in "+r.Driver+" for "+r.JobGroup)
	}
	want := []string{"attachedfs_disk in memory for storage_events", "bucket_b1 in bucket for storage_events"}
	if !slices.Equal(names, want) {
		t.Errorf("queues %q", names)
	}
}
