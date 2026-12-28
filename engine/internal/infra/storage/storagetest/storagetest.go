// Package storagetest checks that a storage backend does what the rest of the
// server relies on. Every kind of backend runs it in its tests.
package storagetest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/fsops"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
)

const patience = 20 * time.Second

// Queues keeps the queues of backends in memory. Nothing reads them, unless a test
// does.
type Queues struct{ memory *queue.Memory }

var _ storage.Queues = Queues{}

// NewQueues returns a Queues without any.
func NewQueues() Queues { return Queues{queue.NewMemory()} }

// Register implements storage.Queues.
func (Queues) Register(context.Context, queue.Registration) error { return nil }

// LookAgain implements storage.Queues.
func (Queues) LookAgain() {}

// Find implements storage.Queues.
func (Queues) Find(context.Context, queue.Owner) (queue.Registered, bool, error) {
	return queue.Registered{}, false, nil
}

// Check implements storage.Queues.
func (Queues) Check(context.Context, queue.Registration) error { return nil }

// Delete implements storage.Queues.
func (Queues) Delete(context.Context, queue.Owner) error { return nil }

// Unregister implements storage.Queues.
func (Queues) Unregister(context.Context, queue.Owner) error { return nil }

// Publish implements storage.Queues.
func (q Queues) Publish(ctx context.Context, r queue.Registration, body []byte) error {
	return q.memory.Queue(r.Name()).Publish(ctx, body)
}

// PublishAndWait implements storage.Queues.
func (q Queues) PublishAndWait(ctx context.Context, r queue.Registration, body []byte) error {
	return q.memory.Queue(r.Name()).PublishAndWait(ctx, body)
}

// Run tests a kind of backend. open returns a new and empty one, whose ID is
// backendID and whose URLs can be reached. One that takes uploads itself reports them in
// queues, before it answers the client. For any other, open returns the queue where the
// reports of the storage end up.
func Run(t *testing.T, backendType, backendID string, open func(t *testing.T, queues storage.Queues) (storage.Backend, queue.Queue)) {
	start := func(t *testing.T) *rig {
		own := NewQueues()
		b, theirs := open(t, own)
		r := &rig{id: backendID, b: b, events: b.UploadEvents(), queue: theirs, answersLast: theirs == nil}
		if r.answersLast {
			r.queue = own.memory.Queue(storage.EventQueue(backendType, backendID).Name())
		}
		return r
	}

	t.Run("a chunk arrives, is read and is deleted", func(t *testing.T) {
		r := start(t)
		data := randomBytes(t, 100_000)
		c, to := r.presign(t, data)
		put := r.put(to, data)
		r.arrival(t, c).done(nil)
		if code := <-put; code/100 != 2 {
			t.Fatalf("the upload was answered with %d", code)
		}

		urls, err := r.b.GenerateChunkDownloadURLs(t.Context(), []fsops.ChunkCopy{c})
		if err != nil {
			t.Fatal(err)
		}
		if !urls[c.ChunkID].ExpiresAt.After(time.Now()) {
			t.Errorf("the download URL expires at %s", urls[c.ChunkID].ExpiresAt)
		}
		if got := get(t, urls[c.ChunkID].URL, ""); !bytes.Equal(got, data) {
			t.Error("other bytes came back")
		}
		if got := get(t, urls[c.ChunkID].URL, "bytes=1000-1999"); !bytes.Equal(got, data[1000:2000]) {
			t.Error("a range came back wrong")
		}
		if size, ok := r.size(t, c); !ok || size != int64(len(data)) {
			t.Errorf("size %d, %v", size, ok)
		}
		for range 2 { // the second time it isn't there
			if err := r.b.DeleteChunks(t.Context(), []fsops.ChunkCopy{c}); err != nil {
				t.Errorf("deleting: %v", err)
			}
			if _, ok := r.size(t, c); ok {
				t.Error("still there after it was deleted")
			}
		}
	})

	t.Run("deleting one copy leaves another", func(t *testing.T) {
		r := start(t)
		data := randomBytes(t, 1000)
		var copies []fsops.ChunkCopy
		for range 2 {
			c, to := r.presign(t, data)
			put := r.put(to, data)
			r.arrival(t, c).done(nil)
			<-put
			copies = append(copies, c)
		}
		if err := r.b.DeleteChunks(t.Context(), copies[:1]); err != nil {
			t.Fatal(err)
		}
		if _, ok := r.size(t, copies[0]); ok {
			t.Error("the deleted copy is still there")
		}
		if _, ok := r.size(t, copies[1]); !ok {
			t.Error("the other copy is gone")
		}
	})

	t.Run("wrong bytes are refused", func(t *testing.T) {
		r := start(t)
		data := randomBytes(t, 1000)
		c, to := r.presign(t, data)
		if code := <-r.put(to, randomBytes(t, 1000)); code/100 == 2 {
			t.Errorf("the upload was answered with %d", code)
		}
		if _, ok := r.size(t, c); ok {
			t.Error("the bytes were stored")
		}
		if a := r.next(t, 100*time.Millisecond); a != nil {
			t.Errorf("an arrival was reported: %q", a.paths)
		}
	})

	t.Run("a wrong size is refused", func(t *testing.T) {
		r := start(t)
		data := randomBytes(t, 1000)
		for _, size := range []int64{999, 1001} {
			c, to := r.presignSized(t, data, size)
			if code := <-r.put(to, data); code/100 == 2 {
				t.Errorf("1000 bytes instead of %d were answered with %d", size, code)
			}
			if _, ok := r.size(t, c); ok {
				t.Error("the bytes were stored")
			}
		}
		if a := r.next(t, 100*time.Millisecond); a != nil {
			t.Errorf("an arrival was reported: %q", a.paths)
		}
	})

	// Whoever got the first report crashed.
	t.Run("an arrival is reported until it is recorded", func(t *testing.T) {
		r := start(t)
		data := randomBytes(t, 1000)
		c, to := r.presign(t, data)
		put := r.put(to, data)
		r.arrival(t, c).done(errors.New("it could not be recorded"))
		if r.answersLast {
			// Nothing else would report it, so the client has to wait.
			select {
			case code := <-put:
				t.Errorf("the upload was answered with %d, but its chunk isn't recorded", code)
			case <-time.After(100 * time.Millisecond):
			}
		}
		r.arrival(t, c).done(nil)
		if code := <-put; code/100 != 2 {
			t.Errorf("the upload was answered with %d", code)
		}
	})
}

type rig struct {
	id     string
	b      storage.Backend
	events storage.UploadEvents
	queue  queue.Queue // where arrivals are reported
	// answersLast says that an upload is answered once its arrival is recorded.
	answersLast bool
}

// arrival is a report of what was stored. done says whether it could be recorded.
type arrival struct {
	paths []string
	done  func(error)
}

// next returns the next report, or nil if there is none for a while.
func (r *rig) next(t *testing.T, wait time.Duration) *arrival {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	msgs, err := r.queue.Receive(ctx, 1, time.Minute, queue.MaxAttempts)
	if err != nil {
		return nil
	}
	paths, err := r.events.Parse(msgs[0].Body)
	if err != nil {
		t.Fatal(err)
	}
	return &arrival{paths, func(failed error) {
		if failed != nil {
			err = r.queue.Hide(t.Context(), msgs, 0)
		} else {
			err = r.queue.Done(t.Context(), msgs)
		}
		if err != nil {
			t.Error(err)
		}
	}}
}

func (r *rig) presign(t *testing.T, data []byte) (fsops.ChunkCopy, storage.Upload) {
	t.Helper()
	return r.presignSized(t, data, int64(len(data)))
}

func (r *rig) presignSized(t *testing.T, data []byte, size int64) (fsops.ChunkCopy, storage.Upload) {
	t.Helper()
	sum := sha256.Sum256(data)
	c := fsops.ChunkCopy{ChunkID: fsops.ChunkID{Hash: hex.EncodeToString(sum[:]), Owner: "org"}, WriteID: nanoid.Must(), BackendID: r.id}
	urls, err := r.b.GenerateChunkUploadURLs(t.Context(), map[fsops.ChunkID]storage.ChunkUploadInfo{
		c.ChunkID: {WriteID: c.WriteID, Path: storage.ChunkPath(c), Size: size},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, urls[c.ChunkID]
}

// put uploads in the background, because a backend may answer only once the arrival
// is done. It returns the status, or 0 if there was no answer.
func (r *rig) put(to storage.Upload, data []byte) <-chan int {
	answered := make(chan int, 1)
	go func() {
		req, err := http.NewRequest(http.MethodPut, to.URL, bytes.NewReader(data))
		if err != nil {
			answered <- 0
			return
		}
		for name, value := range to.Headers {
			req.Header.Set(name, value)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			answered <- 0
			return
		}
		res.Body.Close()
		answered <- res.StatusCode
	}()
	return answered
}

// arrival waits for the report of a copy.
func (r *rig) arrival(t *testing.T, c fsops.ChunkCopy) *arrival {
	t.Helper()
	a := r.next(t, patience)
	if a == nil {
		t.Fatal("no arrival was reported")
	}
	if len(a.paths) != 1 {
		t.Fatalf("paths %q", a.paths)
	}
	if got, ok := storage.ParseChunkPath(r.id, a.paths[0]); !ok || got != c {
		t.Errorf("%q was reported, want %+v", a.paths[0], c)
	}
	return a
}

func (r *rig) size(t *testing.T, c fsops.ChunkCopy) (int64, bool) {
	t.Helper()
	sizes, err := r.b.ChunkSizes(t.Context(), []fsops.ChunkCopy{c})
	if err != nil {
		t.Fatal(err)
	}
	size, ok := sizes[c]
	found, err := r.b.FindChunks(t.Context(), []fsops.ChunkID{c.ChunkID, {Hash: strings.Repeat("0", 64), Owner: c.Owner}, {Hash: c.Hash, Owner: "other"}})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(found, c) != ok || slices.ContainsFunc(found, func(f fsops.ChunkCopy) bool { return f.ChunkID != c.ChunkID }) {
		t.Errorf("it has the size of %+v: %v, but looking for the chunk finds %+v", c, ok, found)
	}
	return size, ok
}

func get(t *testing.T, url, byteRange string) []byte {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode/100 != 2 {
		t.Fatalf("the download was answered with %d, %v", res.StatusCode, err)
	}
	return body
}

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}
