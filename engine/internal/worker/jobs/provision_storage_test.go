package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"platrium/internal/api"
	"platrium/internal/apperr"
	"platrium/internal/fsops"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/storage/storagetest"
	"platrium/internal/secrets"
	"platrium/internal/worker"
)

const secretKey = "s3cret/key+1"

// setup is a server with a worker that can set up storage.
type setup struct {
	*env
	b    *storage.Backends
	disk string
	// unmounted makes the attached disk fail, and full leaves no room on it.
	unmounted, full atomic.Bool
	// url is where the webhook is, and requests what the server would log.
	url      string
	mu       sync.Mutex
	requests []string
}

// fullDisk fails uploads like a disk without room, while full is set.
type fullDisk struct {
	storage.AttachedFSStore
	full *atomic.Bool
}

func (f fullDisk) GetUpload(ctx context.Context, id string) (storage.UploadSession, error) {
	if f.full.Load() {
		return storage.UploadSession{}, &os.PathError{Op: "write", Path: id, Err: syscall.ENOSPC}
	}
	return f.AttachedFSStore.GetUpload(ctx, id)
}

// serve takes the events of storage, as the engine does.
func (s *setup) serve(t *testing.T) {
	r := chi.NewRouter()
	r.Use(api.TokenFromAddress, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			s.requests = append(s.requests, r.RequestURI)
			s.mu.Unlock()
			next.ServeHTTP(w, r)
		})
	})
	r.Post(api.StorageEventsRoute, func(w http.ResponseWriter, r *http.Request) { api.StorageEvents(s.b)(w, r) })
	r.Mount("/api/attachedfs", api.NewAttachedFSHandler(s.Storage).Routes())
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	s.url = srv.URL
}

func (s *setup) logged() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.requests, "\n")
}

func newSetup(t *testing.T) *setup {
	t.Helper()
	s := &setup{env: newEnv(t), disk: filepath.Join(t.TempDir(), "data")}
	s.serve(t)
	s.DB.Cluster.Create().SetSlot(1).SetState("ready").SetDeploymentType("standalone").SetKeyFingerprint("k").SaveX(t.Context())
	keys := secrets.New("k")
	disks := storage.AttachedFS{
		Store: fullDisk{storage.NewAttachedFSStore(s.kv), &s.full}, Queues: s.queues, AppURL: s.url, Keys: keys,
		Disks: storagetest.Disks{Problem: func() error {
			if s.unmounted.Load() {
				return errors.New("the disk isn't mounted")
			}
			return nil
		}},
	}
	s.b = storage.NewBackends(s.DB, s.Storage, keys, disks.Type(),
		storage.S3{Queues: s.queues, AppURL: "https://files.example/app", Endpoint: s.cloud.URL}.Type(), storage.Describe[fakeSettings](fakeStorage{s.queues}),
		storage.GenericStore{Queues: s.queues, AppURL: s.url}.Type())
	s.b.AppURL, s.b.Manifests = s.url, s.Manifests
	s.Backends = s.b
	jobs, err := worker.NewJobController(s.DB, s.queues, []worker.Group{
		{Name: "provisioning", Limit: 3, Jobs: []worker.Handler{worker.Handle(&ProvisionStorage{Backends: s.b}), worker.Handle(&MoveStorage{Backends: s.b})}},
		{Name: storage.EventsGroup, Limit: 1, Jobs: []worker.Handler{
			worker.Handle(&StorageEvents{Chunks: s.Chunks, FSOps: s.FSOps, Storage: s.Storage}, worker.Batch(eventBatch), worker.From(s.Storage.ReadStorageEvent)),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.jobs = jobs
	changed := make(chan struct{}, 1)
	s.b.Changed = func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}
	s.b.Request = func(ctx context.Context, args storage.ProvisionArgs) error { return jobs.Request(ctx, args) }
	s.b.RequestMove = func(ctx context.Context, args storage.MoveArgs) error { return jobs.Request(ctx, args) }
	if err := s.b.EnsureFirst(t.Context(), storage.Config{AttachedPath: s.disk}); err != nil {
		t.Fatal(err)
	}
	if err := s.b.Start(t.Context(), changed); err != nil {
		t.Fatal(err)
	}
	s.work(t)
	return s
}

func fakeValues(fails string) map[string]string {
	return map[string]string{"bucket": "photos", "key": secretKey, "fails": fails}
}

func (s *setup) add(t *testing.T, fails string, byHand bool) string {
	t.Helper()
	id, err := s.b.Add(t.Context(), storage.Added{Name: "Fake", Type: "fake", Settings: fakeValues(fails), ByHand: byHand})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (s *setup) get(t *testing.T, id string) storage.Status {
	t.Helper()
	got, err := s.b.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// until waits until a backend looks as it should.
func (s *setup) until(t *testing.T, id, what string, ok func(storage.Status) bool) storage.Status {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		got := s.get(t, id)
		if ok(got) {
			return got
		}
		if time.Now().After(deadline) {
			var steps []string
			for _, at := range append(got.Steps, got.Teardown...) {
				steps = append(steps, fmt.Sprintf("%s is %s: %s", at.ID, at.State, at.Message))
			}
			t.Fatalf("it was never %s, but %s. %s", what, got.State, strings.Join(steps, "\n"))
		}
	}
}

func (s *setup) untilGone(t *testing.T, id string) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		got, err := s.b.Get(t.Context(), id)
		if errors.Is(err, apperr.ErrNotFound) {
			break
		}
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("it is still there: %+v, %v", got, err)
		}
	}
	all, err := s.queues.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range all {
		if q.Owner.ID == id {
			t.Errorf("the queue %s is still registered", q.Name())
		}
	}
}

func in(state storage.State) func(storage.Status) bool {
	return func(s storage.Status) bool { return s.State == state }
}

func step(s storage.Status, id string) storage.StepStatus {
	for _, at := range s.Steps {
		if at.ID == id {
			return at
		}
	}
	return storage.StepStatus{}
}

// This goes through everything: the job, the queue of the backend, the job that reads
// it, and back.
func TestStorageIsSetUp(t *testing.T) {
	s := newSetup(t)
	id := s.add(t, "nothing", false)
	got := s.until(t, id, "connected", in(storage.StateConnected))
	for _, at := range got.Steps {
		if at.State != storage.StepDone || at.StartedAt == nil || at.EndedAt == nil {
			t.Errorf("step %+v", at)
		}
	}
	if !got.Enabled || len(got.SecretsSet) != 1 || got.SecretsSet[0] != "key" || got.Settings["bucket"] != "photos" {
		t.Errorf("connected as %+v", got)
	}

	// The secret is in nothing that is shown, and not readable in the table.
	shown, err := json.Marshal(got.Settings)
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.DB.StorageBackend.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(shown)+row.Secrets+row.String(), secretKey) {
		t.Error("the secret can be seen")
	}
	if !strings.HasPrefix(row.Secrets, "enc:") {
		t.Errorf("the secrets are stored as %q", row.Secrets)
	}
}

func TestAFailedStepIsTriedAgain(t *testing.T) {
	s := newSetup(t)
	id := s.add(t, "queue_once", false)
	got := s.until(t, id, "failed", in(storage.StateProvisioningFailed))
	if at := step(got, "queue"); at.State != storage.StepFailed || at.Message == "" || step(got, "check").State != storage.StepDone {
		t.Errorf("failed as %+v", got.Steps)
	}
	checked := step(got, "check").EndedAt
	if err := s.b.Retry(t.Context(), id, ""); err != nil {
		t.Fatal(err)
	}
	got = s.until(t, id, "connected", in(storage.StateConnected))
	if !step(got, "check").EndedAt.Equal(*checked) {
		t.Error("a step that was done ran again")
	}
	if err := s.b.Retry(t.Context(), id, ""); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("it could be set up twice: %v", err)
	}
}

func TestAnEventThatNeverComes(t *testing.T) {
	s := newSetup(t)
	id := s.add(t, "event", false)
	got := s.until(t, id, "failed", in(storage.StateProvisioningFailed))
	if at := step(got, "test"); at.State != storage.StepFailed || !strings.Contains(at.Message, "never arrived") {
		t.Errorf("failed as %+v", at)
	}
	// An earlier step can be done again too, and all after it are.
	if err := s.b.Retry(t.Context(), id, "nonsense"); !errors.Is(err, apperr.ErrInvalid) {
		t.Errorf("started at a step that isn't there: %v", err)
	}
	// What was made there couldn't be undone any more.
	if err := s.b.Reconfigure(t.Context(), id, map[string]string{"bucket": "videos", "key": "", "fails": "nothing"}, false); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("the bucket was changed: %v", err)
	}
	if err := s.b.Reconfigure(t.Context(), id, map[string]string{"bucket": "photos", "key": "", "fails": "nothing"}, false); err != nil {
		t.Fatal(err)
	}
	got = s.until(t, id, "connected", in(storage.StateConnected))
	if got.Settings["fails"] != "nothing" || len(got.SecretsSet) != 1 {
		t.Errorf("reconfigured to %+v", got)
	}
}

func TestSettingUpByHand(t *testing.T) {
	s := newSetup(t)
	id := s.add(t, "nothing", true)
	ctx := t.Context()
	at := func(stepID string) storage.StepStatus {
		return step(s.until(t, id, "at "+stepID, func(b storage.Status) bool { return step(b, stepID).State == storage.StepByHand }), stepID)
	}
	queue := at("queue")
	if len(queue.Instructions) != 1 || len(queue.Enter) != 3 {
		t.Fatalf("asks for %+v", queue)
	}
	if raw, _ := json.Marshal(queue.Instructions); strings.Contains(string(raw), secretKey) {
		t.Error("the instructions have the secret")
	}
	if err := s.b.CompleteStep(ctx, id, "queue", nil); !errors.Is(err, apperr.ErrInvalid) {
		t.Errorf("nothing was entered: %v", err)
	}
	if err := s.b.CompleteStep(ctx, id, "notify", nil); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("another step was completed: %v", err)
	}
	other := map[string]string{"queue_url": "https://wrong", "queue_keys": "other", "queue_key": "wrong"}
	if err := s.b.CompleteStep(ctx, id, "queue", other); !errors.Is(err, apperr.ErrInvalid) {
		t.Errorf("keys that don't work: %v", err)
	}
	other["queue_key"] = secretKey
	if err := s.b.CompleteStep(ctx, id, "queue", other); err != nil {
		t.Fatal(err)
	}
	if row, err := s.DB.StorageBackend.Get(ctx, id); err != nil || strings.Contains(fmt.Sprintf("%+v", row.Steps), secretKey) {
		t.Errorf("the key of the queue is with the steps: %v", err)
	}
	if got := at("notify").Instructions[0].Code; got != "https://wrong" {
		t.Errorf("the next step doesn't know what was entered: %q", got)
	}
	if err := s.b.CompleteStep(ctx, id, "notify", nil); err != nil {
		t.Fatal(err)
	}
	// The test finds the mistake, and it can be put right.
	s.until(t, id, "failed", in(storage.StateProvisioningFailed))
	if err := s.b.Retry(ctx, id, "queue"); err != nil {
		t.Fatal(err)
	}
	if got := at("queue").Entered["queue_url"]; got != "https://wrong" {
		t.Errorf("what was entered is offered as %q", got)
	}
	if err := s.b.CompleteStep(ctx, id, "queue", map[string]string{"queue_url": "fake://right", "queue_keys": "same"}); err != nil {
		t.Fatal(err)
	}
	at("notify")
	if err := s.b.CompleteStep(ctx, id, "notify", nil); err != nil {
		t.Fatal(err)
	}
	s.until(t, id, "connected", in(storage.StateConnected))
}

// A worker that died in the middle of a step left the backend like this.
func TestTheSetupSurvivesACrash(t *testing.T) {
	s := newSetup(t)
	id := s.add(t, "event", false)
	s.until(t, id, "failed", in(storage.StateProvisioningFailed))
	old := time.Now().UTC().Add(-time.Hour)
	err := s.DB.StorageBackend.UpdateOneID(id).SetSettings(map[string]string{"bucket": "photos", "fails": "nothing"}).
		SetState(string(storage.StateProvisioning)).SetSteps(nil).SetRunID("dead").SetRunningUntil(old).SetUpdatedAt(old).
		AddVersion(1).Exec(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.b.Look(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.until(t, id, "connected", in(storage.StateConnected))
}

func TestOneRunAtATime(t *testing.T) {
	s := newSetup(t)
	id := s.add(t, "event", false)
	s.until(t, id, "failed", in(storage.StateProvisioningFailed))
	if err := s.DB.StorageBackend.UpdateOneID(id).SetState(string(storage.StateProvisioning)).
		SetRunID("other").SetRunningUntil(time.Now().UTC().Add(time.Hour)).AddVersion(1).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.b.Provision(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if row, _ := s.DB.StorageBackend.Get(t.Context(), id); row.RunID == nil || *row.RunID != "other" {
		t.Errorf("another run took over: %v", row)
	}
	if err := s.b.Provision(t.Context(), "gone"); err != nil {
		t.Errorf("a backend that was removed: %v", err)
	}
}

func TestWhereNewFilesGo(t *testing.T) {
	s := newSetup(t)
	if _, err := s.b.SetStrategy(t.Context(), storage.DefaultPool, storage.Fill); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	look := func() {
		t.Helper()
		if _, err := s.b.Look(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// goTo checks which backend an upload is for.
	goTo := func(id string) {
		t.Helper()
		look()
		hash := hashOf([]byte("new"))
		urls, err := s.Storage.GenerateChunkUploadURLs(ctx, map[fsops.ChunkID]int64{chunkOf(hash): 3})
		if err != nil || !strings.Contains(urls[chunkOf(hash)].URL, "/"+id+"/") {
			t.Errorf("new files don't go to %s: %v %v", id, urls, err)
		}
	}
	goTo("default")
	if err := s.b.SetEnabled(ctx, "default", false); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("the only place for new files was disabled: %v", err)
	}

	second, err := s.b.Add(ctx, storage.Added{Type: storage.AttachedFSType, Settings: map[string]string{"mount_path": t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	s.until(t, second, "connected", in(storage.StateConnected))
	goTo("default") // still, because it is older
	if err := s.b.Remove(ctx, "default"); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("one that is in use was removed: %v", err)
	}

	// Disabled, the files in it still open.
	if err := s.b.SetEnabled(ctx, "default", false); err != nil {
		t.Fatal(err)
	}
	goTo(second)
	if got := s.get(t, "default").State; got != storage.StateDisabled {
		t.Errorf("disabled is shown as %s", got)
	}
	if _, open := s.Storage.GetActiveBackend("default"); !open {
		t.Error("its files don't open any more")
	}

	// It can only go once nothing is in it.
	hash := hashOf([]byte("still there"))
	if _, err := s.Chunks.AddValidatedChunks(ctx, []fsops.ChunkCopy{{ChunkID: chunkOf(hash), WriteID: "w", BackendID: "default"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.b.Remove(ctx, "default"); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("files were lost: %v", err)
	}
	empty := s.add(t, "nothing", false)
	s.until(t, empty, "connected", in(storage.StateConnected))
	s.remove(t, empty)
	s.untilGone(t, empty)
	look()
	if _, open := s.Storage.GetActiveBackend(empty); open {
		t.Error("it is still open")
	}
}

func TestAddingAFolder(t *testing.T) {
	s := newSetup(t)
	ctx := t.Context()
	folder := t.TempDir()
	file := filepath.Join(folder, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	settings := func(path string) map[string]string { return map[string]string{"mount_path": path} }
	id, err := s.b.Add(ctx, storage.Added{Type: storage.AttachedFSType, Settings: settings("data")})
	if err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []struct{ path, problem string }{
		{"data", "full one"}, {filepath.Join(folder, "missing"), "there is no folder"}, {file, "not a folder"},
	} {
		if err := s.b.Reconfigure(ctx, id, settings(wrong.path), false); err != nil && wrong.path != "data" {
			t.Fatal(err)
		}
		got := s.until(t, id, "refused with "+wrong.problem, func(b storage.Status) bool {
			return b.State == storage.StateProvisioningFailed && strings.Contains(step(b, "folder").Message, wrong.problem)
		})
		if _, err := os.Stat(filepath.Join(folder, "missing")); err == nil {
			t.Errorf("the folder was made: %+v", got)
		}
	}
	if err := s.b.Reconfigure(ctx, id, settings(folder), false); err != nil {
		t.Fatal(err)
	}
	s.until(t, id, "connected", in(storage.StateConnected))
	if left, _ := filepath.Glob(filepath.Join(folder, "*", "*")); len(left) != 0 {
		t.Errorf("the test left %v", left)
	}
}

// check has the server look at the attached disk again.
func (s *setup) check(t *testing.T, want storage.State) storage.Status {
	t.Helper()
	if err := s.DB.StorageBackend.Update().ClearCheckedAt().Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.b.Check(t.Context()) // unless the server just does
	return s.until(t, "default", string(want), in(want))
}

func TestAnUnreachableDisk(t *testing.T) {
	s := newSetup(t)
	again := func(want storage.State) storage.Status { return s.check(t, want) }
	// The check that the server starts with is over.
	time.Sleep(50 * time.Millisecond)
	s.unmounted.Store(true)
	if got := again(storage.StateUnreachable); got.Problem != "the disk isn't mounted" {
		t.Errorf("the problem is %q", got.Problem)
	}
	s.unmounted.Store(false)
	if got := again(storage.StateConnected); got.Problem != "" {
		t.Errorf("the problem is still %q", got.Problem)
	}
}

func TestWhatCantBeAdded(t *testing.T) {
	s := newSetup(t)
	for what, a := range map[string]storage.Added{
		"a long name":       {Name: strings.Repeat("a", 101), Type: "fake", Settings: fakeValues("nothing")},
		"an unknown type":   {Name: "a", Type: "floppy"},
		"a missing setting": {Name: "a", Type: "fake", Settings: map[string]string{"bucket": "b"}},
		"an unknown choice": {Name: "a", Type: "fake", Settings: fakeValues("everything")},
		"an extra setting":  {Name: "a", Type: "fake", Settings: map[string]string{"bucket": "b", "key": "k", "fails": "nothing", "more": "x"}},
	} {
		if _, err := s.b.Add(t.Context(), a); !errors.Is(err, apperr.ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
	}
}

// A new installation gets one, which takes files right away. One that has storage already
// gets no other.
func TestTheFirstBackendIsAddedOnce(t *testing.T) {
	s := newSetup(t)
	first := s.get(t, "default")
	if first.State != storage.StateConnected || first.Name != "" || first.Settings["mount_path"] != s.disk {
		t.Errorf("started with %+v", first)
	}
	other := filepath.Join(t.TempDir(), "other")
	if err := s.b.EnsureFirst(t.Context(), storage.Config{AttachedPath: other}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.DB.StorageBackend.Query().Count(t.Context()); n != 1 {
		t.Errorf("%d backends", n)
	}
	if _, err := os.Stat(other); err == nil {
		t.Error("a folder was made for nothing")
	}
}
