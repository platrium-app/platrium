package jobs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/connectors/awscloud/awstest"
	"platrium/internal/fsops"
	"platrium/internal/infra/storage"
)

// moving is a server whose files are on a disk, next to an empty bucket.
type moving struct {
	*setup
	to   string
	data map[string][]byte // by hash
}

func newMoving(t *testing.T, chunks int) *moving {
	t.Helper()
	m := &moving{setup: newSetup(t), data: map[string][]byte{}}
	m.to = m.addS3(t, false)
	m.until(t, m.to, "connected", in(storage.StateConnected))
	b := m.look(t, "default")
	for i := range chunks {
		data := fmt.Appendf(nil, "chunk %d", i)
		m.data[hashOf(data)] = data
		putChunk(t, b, "default", data)
	}
	m.allIn(t, "default")
	return m
}

func (m *moving) look(t *testing.T, id string) storage.Backend {
	t.Helper()
	if _, err := m.b.Look(t.Context()); err != nil {
		t.Fatal(err)
	}
	b, ok := m.Storage.GetActiveBackend(id)
	if !ok {
		t.Fatalf("%s isn't open", id)
	}
	return b
}

// allIn waits until the copy that counts of every chunk is in a backend.
func (m *moving) allIn(t *testing.T, id string) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		there := 0
		for hash, meta := range m.records(t) {
			if m.data[hash] != nil && meta.StorageBackend == id && meta.State == fsops.ChunkStateValidated {
				there++
			}
		}
		if there == len(m.data) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d chunks are in %s", there, len(m.data), id)
		}
	}
}

// readAll reads every chunk with a link, as a client does. If the chunk isn't there any more,
// it asks for another link once.
func (m *moving) readAll(ctx context.Context) error {
	ids := make([]fsops.ChunkID, 0, len(m.data))
	for hash := range m.data {
		ids = append(ids, chunkOf(hash))
	}
	urls, err := m.Storage.GenerateChunkDownloadURLs(ctx, ids)
	if err != nil {
		return err
	}
	get := func(url string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		return http.DefaultClient.Do(req)
	}
	for _, id := range ids {
		res, err := get(urls[id].URL)
		if err == nil && res.StatusCode == http.StatusNotFound {
			res.Body.Close()
			if urls, err = m.Storage.GenerateChunkDownloadURLs(ctx, ids); err == nil {
				res, err = get(urls[id].URL)
			}
		}
		if err != nil {
			return err
		}
		got, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != http.StatusOK || !bytes.Equal(got, m.data[id.Hash]) {
			return fmt.Errorf("chunk %s: %s, %q, %w", id, res.Status, got, err)
		}
	}
	return nil
}

func (m *moving) start(t *testing.T) {
	t.Helper()
	if err := m.b.Move(t.Context(), "default", m.to); err != nil {
		t.Fatal(err)
	}
}

func (m *moving) onDisk(t *testing.T) (names []string) {
	t.Helper()
	err := filepath.WalkDir(filepath.Join(m.setup.disk, "chunk"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			names = append(names, d.Name())
		}
		return err
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return names
}

func moveIs(state storage.MoveState) func(storage.Status) bool {
	return func(s storage.Status) bool { return s.Move != nil && s.Move.State == state }
}

func TestMovingAllFiles(t *testing.T) {
	m := newMoving(t, 250)
	ctx := t.Context()
	source, late := m.look(t, "default"), []byte("late")

	// People read all the time, and unused chunks are deleted meanwhile.
	reading, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		for reading.Err() == nil {
			if err := m.readAll(reading); err != nil && reading.Err() == nil {
				t.Errorf("while files move: %v", err)
				return
			}
		}
	})
	wg.Go(func() {
		for reading.Err() == nil {
			if _, err := m.gc().Run(reading, ChunkGCArgs{}); err != nil && reading.Err() == nil {
				t.Errorf("chunkgc: %v", err)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	m.start(t)
	m.until(t, "default", "moving", func(s storage.Status) bool { return s.State == storage.StateMigrating && !s.Enabled })
	putChunk(t, source, "default", late) // by a client that got its link before
	got := m.until(t, "default", "done", moveIs(storage.MoveDone))
	stop()
	wg.Wait()
	m.data[hashOf(late)] = late

	if v := got.Move; v.Moved != 251 || v.Bytes < 1000 || v.Progress != 1 || len(v.Unreadable) != 0 || v.EndedAt == nil || v.To != m.to || got.State != storage.StateDisabled {
		t.Errorf("done: %+v, %s", v, got.State)
	}
	if err := m.readAll(ctx); err != nil {
		t.Error(err)
	}
	if left := m.onDisk(t); len(left) != 0 {
		t.Errorf("%d chunks are still on the disk", len(left))
	}
	if n := len(m.cloud.Objects("files")); n != 251 {
		t.Errorf("the bucket has %d objects", n)
	}
	for hash, meta := range m.records(t) {
		if meta.Second != (fsops.SecondCopy{}) {
			t.Errorf("%s has a second copy: %+v", hash, meta)
		}
	}

	// An upload that ends only now follows by itself.
	later := []byte("later")
	putChunk(t, source, "default", later)
	m.data[hashOf(later)] = later
	for deadline := time.Now().Add(20 * time.Second); len(m.onDisk(t)) != 0 || !moveIs(storage.MoveDone)(m.get(t, "default")); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("a late upload stays on the disk: %+v", m.get(t, "default").Move)
		}
		m.look(t, "default")
	}
	m.allIn(t, m.to)
	if err := m.b.Remove(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	m.untilGone(t, "default")
	if err := m.readAll(ctx); err != nil {
		t.Error(err)
	}
}

// All chunks fit into one run, and storage is slow.
func TestAMoveSaysHowFarItIs(t *testing.T) {
	m := newMoving(t, 90)
	m.cloud.WritesTake = 400 * time.Millisecond
	m.start(t)
	between, last := 0, storage.MoveStatus{}
	m.until(t, "default", "done", func(s storage.Status) bool {
		if s.Move.Progress < last.Progress || s.Move.Moved < last.Moved || s.Move.Bytes < last.Bytes {
			t.Errorf("it went from %+v back to %+v", last, *s.Move)
		}
		if s.Move.Progress > last.Progress && s.Move.Progress < 1 {
			between++
			if s.Move.Moved == 0 || s.Move.Bytes == 0 {
				t.Errorf("it moved nothing: %+v", *s.Move)
			}
			if left := len(m.onDisk(t)); left > 90-s.Move.Moved+8 {
				t.Errorf("%d moved, and %d are still on the disk", s.Move.Moved, left)
			}
		}
		last = *s.Move
		return s.Move.State == storage.MoveDone
	})
	if between < 2 || last.Moved != 90 {
		t.Errorf("%d steps between 0 and 1, and %d chunks", between, last.Moved)
	}
}

func TestAMoveWithDamagedAndMissingChunks(t *testing.T) {
	m := newMoving(t, 20)
	bad := map[string]bool{}
	for i, name := range m.onDisk(t)[:2] {
		c, _ := storage.ParseChunkName("org/" + name)
		file := filepath.Join(m.setup.disk, storage.ChunkPath(c))
		bad[c.ChunkID.String()] = true
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			if err := os.WriteFile(file, []byte("other"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	m.start(t)
	got := m.until(t, "default", "done", moveIs(storage.MoveDone))
	if v := got.Move; v.Moved != 18 || len(v.Unreadable) != 2 || !bad[v.Unreadable[0]] || !bad[v.Unreadable[1]] {
		t.Errorf("%+v, want %v", v, bad)
	}
	if err := m.b.Remove(t.Context(), "default"); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("chunks that nobody could read were given up: %v", err)
	}
	// It can be tried again, such as after the disk was repaired.
	m.start(t)
	if got := m.until(t, "default", "done again", moveIs(storage.MoveDone)); len(got.Move.Unreadable) != 2 {
		t.Errorf("%+v", got.Move)
	}
}

func TestAMoveWaitsForStorageThatFails(t *testing.T) {
	m := newMoving(t, 30)
	ctx := t.Context()
	m.cloud.Deny("PUT object", true)
	m.start(t)
	got := m.until(t, "default", "stuck", func(s storage.Status) bool { return s.Move.Problem != "" })
	if v := got.Move; v.State != storage.MoveRunning || v.RetryAt == nil || !v.RetryAt.After(time.Now()) || !strings.Contains(v.Problem, "403") ||
		strings.Contains(v.Problem, "Signature") || strings.Contains(v.Problem, awstest.Keys.Secret) {
		t.Errorf("%+v", v)
	}
	if err := m.readAll(ctx); err != nil {
		t.Error(err)
	}
	m.cloud.Deny("PUT object", false)
	if err := m.b.ResumeMove(ctx, storage.MoveArgs{Backend: "default"}); err != nil {
		t.Fatal(err)
	}
	m.until(t, "default", "done", moveIs(storage.MoveDone))
	if n := len(m.cloud.Objects("files")); n != 30 {
		t.Errorf("the bucket has %d objects", n)
	}
	if err := m.readAll(ctx); err != nil {
		t.Error(err)
	}
}

func TestStoppingAMove(t *testing.T) {
	m := newMoving(t, 220)
	ctx := t.Context()
	// The first part moves, and the second is on its way when it fails.
	stop := make(chan struct{})
	go func() {
		defer close(stop)
		for len(m.cloud.Objects("files")) < 120 && ctx.Err() == nil {
			time.Sleep(time.Millisecond)
		}
		m.cloud.Deny("PUT object", true)
	}()
	m.start(t)
	<-stop
	m.until(t, "default", "stuck", func(s storage.Status) bool { return s.Move.Problem != "" })
	if err := m.b.PauseMove(ctx, storage.MoveArgs{Backend: "default"}); err != nil {
		t.Fatal(err)
	}
	if got := m.get(t, "default"); got.State != storage.StateDisabled || got.Move.State != storage.MovePaused {
		t.Errorf("paused: %s, %+v", got.State, got.Move)
	}
	for what, err := range map[string]error{
		"enable the old one": m.b.SetEnabled(ctx, "default", true), "disable the new one": m.b.SetEnabled(ctx, m.to, false),
		"remove the old one": m.b.Remove(ctx, "default"), "start again": m.b.Move(ctx, "default", m.to),
		"pause again": m.b.PauseMove(ctx, storage.MoveArgs{Backend: "default"}),
	} {
		if !errors.Is(err, apperr.ErrConflict) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if err := m.b.StopMove(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	if err := m.b.SetEnabled(ctx, "default", true); err != nil {
		t.Error(err)
	}
	m.until(t, "default", "cleaned up", func(s storage.Status) bool { return s.Move == nil })
	where := map[string]int{}
	for _, meta := range m.records(t) {
		where[meta.StorageBackend]++
		if meta.Second != (fsops.SecondCopy{}) {
			t.Errorf("a second copy is left: %+v", meta)
		}
	}
	if where["default"] == 0 || where[m.to] == 0 || where["default"]+where[m.to] != 220 {
		t.Errorf("chunks are in %v", where)
	}
	if disk, bucket := len(m.onDisk(t)), len(m.cloud.Objects("files")); disk != where["default"] || bucket != where[m.to] {
		t.Errorf("%d are on the disk and %d in the bucket, not %v", disk, bucket, where)
	}
	if err := m.readAll(ctx); err != nil {
		t.Error(err)
	}

	// And all the way back.
	m.cloud.Deny("PUT object", false)
	if err := m.b.Move(ctx, m.to, "default"); err != nil {
		t.Fatal(err)
	}
	m.allIn(t, "default")
	if err := m.readAll(ctx); err != nil {
		t.Error(err)
	}
	// Uploads to the bucket could still end, so it isn't done.
	time.Sleep(time.Second)
	if got := m.get(t, m.to); got.Move == nil || got.Move.State != storage.MoveRunning || got.Move.Progress != 1 || got.Move.WaitsUntil == nil {
		t.Errorf("%+v", got.Move)
	}
	if n := len(m.cloud.Objects("files")); n != 0 {
		t.Errorf("the bucket still has %d", n)
	}
}

// A worker dies in the middle again and again, and its message is lost with it.
func TestAMoveSurvivesCrashes(t *testing.T) {
	m := newMoving(t, 150)
	ctx := t.Context()
	m.b.RequestMove = func(context.Context, storage.MoveArgs) error { return nil }
	m.start(t)
	for try := range 200 {
		running, crash := context.WithTimeout(ctx, time.Duration(try%12)*3*time.Millisecond)
		_ = m.b.MoveFiles(running, storage.MoveArgs{Backend: "default"})
		crash()
		if m.get(t, "default").Move.State == storage.MoveDone {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	for deadline := time.Now().Add(20 * time.Second); m.get(t, "default").Move.State != storage.MoveDone; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%+v", m.get(t, "default").Move)
		}
		if err := m.b.MoveFiles(ctx, storage.MoveArgs{Backend: "default"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.readAll(ctx); err != nil {
		t.Error(err)
	}
	if disk, bucket := len(m.onDisk(t)), len(m.cloud.Objects("files")); disk != 0 || bucket != 150 {
		t.Errorf("%d are on the disk and %d in the bucket", disk, bucket)
	}
}

// Several workers got the message.
func TestOneRunMovesFilesAtATime(t *testing.T) {
	m := newMoving(t, 120)
	m.start(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for m.get(t, "default").Move.State != storage.MoveDone && t.Context().Err() == nil && !t.Failed() {
				if err := m.b.MoveFiles(t.Context(), storage.MoveArgs{Backend: "default"}); err != nil {
					t.Error(err)
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
	wg.Wait()
	if got := m.get(t, "default").Move; got.Moved != 120 {
		t.Errorf("%+v", got)
	}
	if disk, bucket := len(m.onDisk(t)), len(m.cloud.Objects("files")); disk != 0 || bucket != 120 {
		t.Errorf("%d are on the disk and %d in the bucket", disk, bucket)
	}
}

func TestWhereFilesCanMove(t *testing.T) {
	m := newMoving(t, 0)
	ctx := t.Context()
	unready := m.add(t, "event", false)
	for what, to := range map[string]string{"itself": "default", "nothing": "none", "one that isn't set up": unready} {
		if err := m.b.Move(ctx, "default", to); !errors.Is(err, apperr.ErrInvalid) {
			t.Errorf("to %s: %v", what, err)
		}
	}
	if err := m.b.Move(ctx, unready, m.to); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("from one that isn't set up: %v", err)
	}
	if got := m.get(t, "default"); !got.Enabled || got.Move != nil {
		t.Errorf("changed to %+v", got)
	}
}
