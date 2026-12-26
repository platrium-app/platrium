//go:build !embed_ui

package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/fsops"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/storage"
	"platrium/internal/secrets"
	"platrium/internal/worker"
)

const secretKey = "s3cret/key+1"

// setup is a server with a worker that can set up the mock storage. A second of the
// mock takes a millisecond.
type setup struct {
	*env
	b    *storage.Backends
	disk string
	// unmounted makes the attached disk fail.
	unmounted atomic.Bool
}

func newSetup(t *testing.T) *setup {
	t.Helper()
	s := &setup{env: newEnv(t), disk: t.TempDir()}
	keys := secrets.New("k")
	disks := storage.AttachedFS{
		Store: storage.NewAttachedFSStore(s.kv), Queues: s.queues, AppURL: "http://localhost:3000", Keys: keys,
		Claim: func(context.Context, string, string) error {
			if s.unmounted.Load() {
				return errors.New("the disk isn't mounted")
			}
			return nil
		},
	}
	s.b = storage.NewBackends(s.DB, s.Storage, keys, disks.Type(), storage.Mock{Queues: s.queues, Second: time.Millisecond}.Type())
	s.Backends = s.b
	jobs, err := worker.NewJobController(s.DB, s.queues, []worker.Group{
		{Name: "provisioning", Limit: 3, Jobs: []worker.Handler{worker.Handle(&ProvisionStorage{Backends: s.b})}},
		{Name: storage.EventsGroup, Limit: 1, Jobs: []worker.Handler{
			worker.Handle(&StorageEvents{Chunks: s.Chunks, Storage: s.Storage}, worker.Batch(eventBatch), worker.From(s.Storage.ReadStorageEvent)),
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
	if err := s.b.Ensure(t.Context(), storage.First{ID: "default", Name: "Disk", Type: storage.AttachedFSType, Settings: map[string]string{"mount_path": s.disk}}); err != nil {
		t.Fatal(err)
	}
	if err := s.b.Start(t.Context(), changed); err != nil {
		t.Fatal(err)
	}
	s.work(t)
	return s
}

func mockValues(fails string) map[string]string {
	return map[string]string{"bucket": "photos", "key": secretKey, "pace": "0", "fails": fails}
}

func (s *setup) add(t *testing.T, fails string, byHand bool) string {
	t.Helper()
	id, err := s.b.Add(t.Context(), storage.Added{Name: "Mock", Type: "mock", Settings: mockValues(fails), ByHand: byHand})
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
			t.Fatalf("it was never %s: %+v", what, got)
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
	if got.NewFiles || !got.Enabled || len(got.SecretsSet) != 1 || got.SecretsSet[0] != "key" || got.Settings["bucket"] != "photos" {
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
	if err := s.b.Reconfigure(t.Context(), id, map[string]string{"bucket": "videos", "key": "", "pace": "0", "fails": "nothing"}, false); err != nil {
		t.Fatal(err)
	}
	got = s.until(t, id, "connected", in(storage.StateConnected))
	if got.Settings["bucket"] != "videos" || len(got.SecretsSet) != 1 {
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
	if len(queue.Instructions) != 2 || len(queue.Enter) != 1 {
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
	if err := s.b.CompleteStep(ctx, id, "queue", map[string]string{"queue_url": "https://wrong"}); err != nil {
		t.Fatal(err)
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
	if err := s.b.CompleteStep(ctx, id, "queue", map[string]string{"queue_url": "mock://right"}); err != nil {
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
	err := s.DB.StorageBackend.UpdateOneID(id).SetSettings(map[string]string{"bucket": "photos", "pace": "0", "fails": "nothing"}).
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
	ctx := t.Context()
	first := s.get(t, "default")
	if !first.NewFiles || first.State != storage.StateConnected {
		t.Fatalf("started with %+v", first)
	}
	if err := s.b.SetEnabled(ctx, "default", false); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("the only place for new files was disabled: %v", err)
	}
	if err := s.b.Remove(ctx, "default"); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("the only place for new files was removed: %v", err)
	}
	mock := s.add(t, "nothing", false)
	s.until(t, mock, "connected", in(storage.StateConnected))
	if err := s.b.UseForNewFiles(ctx, mock); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("files would go into a mock: %v", err)
	}

	// A second disk, as if it had been added.
	if err := s.DB.StorageBackend.Create().SetID("second").SetName("Second").SetType(storage.AttachedFSType).
		SetSettings(map[string]string{"mount_path": t.TempDir()}).SetState(string(storage.StateConnected)).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.b.UseForNewFiles(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.b.Look(ctx); err != nil {
		t.Fatal(err)
	}
	if s.get(t, "default").NewFiles || !s.get(t, "second").NewFiles {
		t.Error("new files don't go to the second disk")
	}
	urls, err := s.Storage.GenerateChunkUploadURLs(ctx, []string{hashOf([]byte("new"))})
	if err != nil || len(urls) != 1 {
		t.Errorf("no upload: %v %v", urls, err)
	}

	// Disabled, the files in it still open.
	if err := s.b.SetEnabled(ctx, "default", false); err != nil {
		t.Fatal(err)
	}
	if got := s.get(t, "default").State; got != storage.StateDisabled {
		t.Errorf("disabled is shown as %s", got)
	}
	if _, open := s.Storage.GetActiveBackend("default"); !open {
		t.Error("its files don't open any more")
	}
	if err := s.b.UseForNewFiles(ctx, "default"); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("a disabled backend gets new files: %v", err)
	}

	// It can only go once nothing is in it.
	hash := hashOf([]byte("still there"))
	if _, err := s.Chunks.AddValidatedChunks(ctx, []fsops.ChunkCopy{{Hash: hash, WriteID: "w", BackendID: "default"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.b.Remove(ctx, "default"); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("files were lost: %v", err)
	}
	if err := s.b.Remove(ctx, mock); err != nil {
		t.Errorf("the mock can't be removed: %v", err)
	}
	if _, err := s.b.Get(ctx, mock); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("it is still there: %v", err)
	}
	if _, err := s.b.Look(ctx); err != nil {
		t.Fatal(err)
	}
	if _, open := s.Storage.GetActiveBackend(mock); open {
		t.Error("it is still open")
	}
	registered, err := s.queues.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range registered {
		if q.Owner.ID == mock {
			t.Error("its queue is still registered")
		}
	}
}

func TestAnUnreachableDisk(t *testing.T) {
	s := newSetup(t)
	again := func(want storage.State) storage.Status {
		t.Helper()
		if err := s.DB.StorageBackend.Update().ClearCheckedAt().Exec(t.Context()); err != nil {
			t.Fatal(err)
		}
		s.b.Check(t.Context()) // unless the server just does
		return s.until(t, "default", string(want), in(want))
	}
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
		"no name":           {Name: "  ", Type: "mock", Settings: mockValues("nothing")},
		"an unknown type":   {Name: "a", Type: "floppy"},
		"a built-in type":   {Name: "a", Type: storage.AttachedFSType, Settings: map[string]string{"mount_path": "/"}},
		"a missing setting": {Name: "a", Type: "mock", Settings: map[string]string{"bucket": "b"}},
		"an unknown choice": {Name: "a", Type: "mock", Settings: mockValues("everything")},
		"an extra setting":  {Name: "a", Type: "mock", Settings: map[string]string{"bucket": "b", "key": "k", "pace": "0", "fails": "nothing", "more": "x"}},
	} {
		if _, err := s.b.Add(t.Context(), a); !errors.Is(err, apperr.ErrInvalid) {
			t.Errorf("%s: %v", what, err)
		}
	}
	if types := s.b.Types(); len(types) != 1 || types[0].Name != "mock" {
		t.Errorf("types %+v", types)
	}
}

// Two engines may start at once with an empty table, and one that has other backends
// doesn't get the first one back.
func TestTheFirstBackendIsAddedOnce(t *testing.T) {
	s := newSetup(t)
	other := storage.First{ID: "other", Name: "x", Type: storage.AttachedFSType}
	if err := s.b.Ensure(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.DB.StorageBackend.Query().Count(t.Context()); n != 1 {
		t.Errorf("%d backends", n)
	}
	if _, err := os.Stat(s.disk); err != nil {
		t.Error(err)
	}
	err := s.DB.StorageBackend.Create().SetName("two").SetType("mock").SetState("CONNECTED").SetUploadSlot(1).Exec(t.Context())
	if !ent.IsConstraintError(err) {
		t.Errorf("two backends take new files: %v", err)
	}
}
