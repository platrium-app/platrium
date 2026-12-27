package worker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/framework/driver"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/queue"
	"platrium/internal/secrets"
)

type noteArgs struct {
	Text string `json:"text" help:"What to note."`
}

func (noteArgs) JobName() string { return "note" }

// noteJob gets what its messages say.
type noteJob func(ctx context.Context, notes []string) error

func (noteJob) Description() string { return "A test." }

func (j noteJob) Run(ctx context.Context, a noteArgs) (string, error) {
	return "", j(ctx, []string{a.Text})
}

func (j noteJob) RunBatch(ctx context.Context, args []noteArgs) error {
	var notes []string
	for _, a := range args {
		notes = append(notes, a.Text)
	}
	return j(ctx, notes)
}

// external is a queue service that this server doesn't own, such as the events of a
// bucket. Every engine sees the same queues.
type external struct{ *queue.Memory }

func (external) Shareable() bool                              { return true }
func (external) Check() []string                              { return nil }
func (e external) Open(context.Context) (queue.Broker, error) { return e, nil }

func (e external) External(a queue.Attributes) (queue.Queue, error) {
	if a["url"] == "" {
		return nil, errors.New("it needs a url")
	}
	return e.Queue(a["url"]), nil
}

// events is a queue of somebody else, which a job reads.
func events(id, url, group string) queue.Registration {
	return queue.Registration{
		Owner: queue.Owner{Kind: "bucket", ID: id}, JobGroup: group,
		External: true, Driver: "external", Attributes: queue.Attributes{"url": url},
	}
}

func backends(e external) queue.Backends {
	b := queue.Config{Broker: "memory"}.Backends(false)
	b.Drivers["external"] = driver.Driver[queue.Broker](e)
	return b
}

func newQueues(t *testing.T, d *db.DB, e external) *queue.Controller {
	t.Helper()
	c, err := queue.NewController(t.Context(), d, secrets.New("test"), "c1", backends(e))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// startNotes runs a worker for one job, which does limit things at once.
func startNotes(t *testing.T, queues *queue.Controller, d *db.DB, limit int, job noteJob, options ...Option) (jobs *JobController, stop func()) {
	t.Helper()
	jobs, err := NewJobController(d, queues, []Group{{Name: "notes", Limit: limit, Jobs: []Handler{Handle(job, options...)}}})
	if err != nil {
		t.Fatal(err)
	}
	w := New(jobs)
	w.check, w.messageLease, w.minRetry = 20*time.Millisecond, 60*time.Millisecond, 5*time.Millisecond
	w.finish = 500 * time.Millisecond
	return jobs, start(t, w)
}

func startOwnNotes(t *testing.T, limit int, job noteJob, options ...Option) (jobs *JobController, stop func()) {
	t.Helper()
	d := dbtest.New(t)
	return startNotes(t, newQueues(t, d, external{queue.NewMemory()}), d, limit, job, options...)
}

func requestAndWait(t *testing.T, jobs *JobController, text string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := jobs.RequestAndWait(ctx, noteArgs{text}); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
}

func TestRequestsThatPileUpAreHandledTogether(t *testing.T) {
	sizes, release := make(chan int, 10), make(chan struct{})
	jobs, _ := startOwnNotes(t, 1, func(_ context.Context, notes []string) error {
		sizes <- len(notes)
		<-release
		return nil
	}, Batch(3))
	if err := jobs.Request(t.Context(), noteArgs{"first"}); err != nil {
		t.Fatal(err)
	}
	if n := <-sizes; n != 1 {
		t.Fatalf("the first batch has %d", n)
	}
	for range 4 {
		if err := jobs.Request(t.Context(), noteArgs{"more"}); err != nil {
			t.Fatal(err)
		}
	}
	close(release)
	if a, b := <-sizes, <-sizes; a != 3 || b != 1 {
		t.Errorf("batches of %d and %d, want 3 and 1", a, b)
	}
}

func TestLimitIsHowManyRunAtOnce(t *testing.T) {
	var running, most atomic.Int32
	jobs, _ := startOwnNotes(t, 3, func(context.Context, []string) error {
		n := running.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		running.Add(-1)
		return nil
	})
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() { requestAndWait(t, jobs, "a") })
	}
	wg.Wait()
	if n := most.Load(); n != 3 {
		t.Errorf("%d ran at once, want 3", n)
	}
}

func TestFailedRequestsAreTriedAgain(t *testing.T) {
	var runs atomic.Int32
	jobs, _ := startOwnNotes(t, 1, func(context.Context, []string) error {
		switch runs.Add(1) {
		case 1:
			return errors.New("it broke")
		case 2:
			panic("it broke badly")
		}
		return nil
	})
	requestAndWait(t, jobs, "a")
	if n := runs.Load(); n != 3 {
		t.Errorf("handled %d times, want 3", n)
	}
}

// While a job works on a message, nobody else may get it.
func TestALongRunKeepsItsMessages(t *testing.T) {
	var runs atomic.Int32
	jobs, _ := startOwnNotes(t, 2, func(context.Context, []string) error {
		runs.Add(1)
		time.Sleep(300 * time.Millisecond) // five times the lease
		return nil
	}) // there is room for another one
	requestAndWait(t, jobs, "a")
	if n := runs.Load(); n != 1 {
		t.Errorf("handled %d times", n)
	}
}

func TestStoppingLetsABatchFinish(t *testing.T) {
	started := make(chan struct{})
	jobs, stop := startOwnNotes(t, 1, func(ctx context.Context, _ []string) error {
		close(started)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
			return nil
		}
	})
	sent := make(chan error, 1)
	go func() { sent <- jobs.RequestAndWait(context.Background(), noteArgs{"a"}) }()
	<-started
	stop()
	select {
	case err := <-sent:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(time.Second):
		t.Error("the batch was not finished")
	}
}

// A request may be made before any worker looks, or while the database is away.
func TestARequestBeforeTheWorkerStarts(t *testing.T) {
	d := dbtest.New(t)
	queues := newQueues(t, d, external{queue.NewMemory()})
	early, err := NewJobController(d, queues, []Group{{Name: "notes", Limit: 1, Jobs: []Handler{Handle(noteJob(nil))}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := early.Request(t.Context(), noteArgs{"early"}); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	startNotes(t, queues, d, 1, func(_ context.Context, notes []string) error { got <- notes[0]; return nil })
	select {
	case note := <-got:
		if note != "early" {
			t.Errorf("got %q", note)
		}
	case <-time.After(10 * time.Second):
		t.Error("nobody handled it")
	}
}

// fromLines reads the messages of the external queue: one note per line.
var fromLines = From(func(_ context.Context, owner queue.Owner, message []byte) ([]noteArgs, error) {
	if string(message) == "nonsense" {
		return nil, fmt.Errorf("%w: nonsense", apperr.ErrInvalid)
	}
	var out []noteArgs
	for line := range strings.Lines(string(message)) {
		out = append(out, noteArgs{owner.ID + ":" + strings.TrimSpace(line)})
	}
	return out, nil
})

// Another process registers a queue while this worker runs, and removes it again.
// All that this one has to go by is the table.
func TestWorkersFollowTheTable(t *testing.T) {
	d := dbtest.New(t)
	e := external{queue.NewMemory()}
	notes := make(chan string, 100)
	startNotes(t, newQueues(t, d, e), d, 1, func(_ context.Context, got []string) error {
		for _, n := range got {
			notes <- n
		}
		return nil
	}, Batch(2), fromLines)
	expect := func(want ...string) {
		t.Helper()
		var got []string
		for range want {
			select {
			case n := <-notes:
				got = append(got, n)
			case <-time.After(10 * time.Second):
				t.Fatalf("got only %q, want %q", got, want)
			}
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	publish := func(address, body string) {
		t.Helper()
		if err := e.Queue(address).Publish(t.Context(), []byte(body)); err != nil {
			t.Fatal(err)
		}
	}

	other := newQueues(t, d, e)
	r := events("b1", "https://b1", "notes")
	publish("https://b1", "waiting")
	if err := other.Register(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	expect("b1:waiting")
	publish("https://b1", "nonsense") // is skipped, and holds up nothing
	publish("https://b1", "1\n2\n3\n4\n5")
	expect("b1:1", "b1:2", "b1:3", "b1:4", "b1:5")

	// The queue moves.
	r.Attributes = queue.Attributes{"url": "https://b1/new"}
	if err := other.Register(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	publish("https://b1/new", "moved")
	expect("b1:moved")

	// One for a group that only a newer version has.
	if err := other.Register(t.Context(), events("later", "https://later", "later")); err != nil {
		t.Fatal(err)
	}
	publish("https://later", "kept")

	if err := other.Unregister(t.Context(), r.Owner); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // ten looks
	publish("https://b1/new", "after")
	select {
	case n := <-notes:
		t.Errorf("%q was read from a queue that is gone", n)
	case <-time.After(100 * time.Millisecond):
	}
	for address, want := range map[string]string{"https://b1/new": "after", "https://later": "kept"} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		msgs, err := e.Queue(address).Receive(ctx, 10, time.Minute, queue.MaxAttempts)
		cancel()
		if err != nil || len(msgs) != 1 || string(msgs[0].Body) != want {
			t.Errorf("%s has %d messages, %v, want %q", address, len(msgs), err, want)
		}
	}
}

// Work that was started before its queue was removed is finished.
func TestUnregisterLetsABatchFinish(t *testing.T) {
	d := dbtest.New(t)
	e := external{queue.NewMemory()}
	queues := newQueues(t, d, e)
	started, ended := make(chan struct{}), make(chan error, 1)
	startNotes(t, queues, d, 1, func(ctx context.Context, _ []string) error {
		close(started)
		select {
		case <-ctx.Done():
		case <-time.After(time.Second): // longer than a stopping worker would wait
		}
		ended <- ctx.Err()
		return ctx.Err()
	}, fromLines)
	if err := queues.Register(t.Context(), events("b", "b", "notes")); err != nil {
		t.Fatal(err)
	}
	if err := e.Queue("b").Publish(t.Context(), []byte("a")); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := queues.Unregister(t.Context(), queue.Owner{Kind: "bucket", ID: "b"}); err != nil {
		t.Fatal(err)
	}
	if err := <-ended; err != nil {
		t.Errorf("it was stopped: %v", err)
	}
}

// Messages of ours that don't fit are for a newer version, so they stay.
func TestArgsOfANewerVersionStay(t *testing.T) {
	d := dbtest.New(t)
	queues := newQueues(t, d, external{queue.NewMemory()})
	jobs, _ := startNotes(t, queues, d, 1, func(context.Context, []string) error { return nil }, Batch(5))
	answered := make(chan error, 1)
	go func() {
		answered <- queues.PublishAndWait(context.Background(), jobs.groups[0].queue(), []byte(`{"job":"note","args":{"text":"a","color":"red"}}`))
	}()
	requestAndWait(t, jobs, "b") // goes on meanwhile
	select {
	case err := <-answered:
		if !errors.Is(err, queue.ErrDropped) {
			t.Errorf("it counts as handled: %v", err)
		}
	case <-time.After(50 * time.Millisecond):
	}
}

// Administrators start jobs that run at set times, and no others.
func TestQueueJobsAreNotListed(t *testing.T) {
	d := dbtest.New(t)
	jobs, err := NewJobController(d, newQueues(t, d, external{queue.NewMemory()}), one(Handle(noteJob(nil))))
	if err != nil {
		t.Fatal(err)
	}
	if list, err := jobs.Jobs(t.Context()); err != nil || len(list) != 0 {
		t.Errorf("listed %+v, %v", list, err)
	}
	if err := jobs.RequestJSON(t.Context(), "note", []byte(`{"text":"a"}`)); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("got %v", err)
	}
}

// A job that reads the queues of others has none that would always be empty, and
// nobody can ask for it in a way that it can't read.
func TestAJobForMessagesOfOthers(t *testing.T) {
	d := dbtest.New(t)
	queues := newQueues(t, d, external{queue.NewMemory()})
	jobs, _ := startNotes(t, queues, d, 1, func(context.Context, []string) error { return nil }, fromLines)
	if err := jobs.Request(t.Context(), noteArgs{"a"}); err == nil {
		t.Error("it was requested")
	}
	time.Sleep(100 * time.Millisecond) // five looks
	if list, err := queues.List(t.Context()); err != nil || len(list) != 0 {
		t.Errorf("registered %+v, %v", list, err)
	}
}

// What we wrote ourselves is never skipped, because a newer version may read it. An
// upload that was answered would otherwise be lost.
func TestOurOwnMessagesAreNotSkipped(t *testing.T) {
	d := dbtest.New(t)
	queues := newQueues(t, d, external{queue.NewMemory()})
	startNotes(t, queues, d, 1, func(context.Context, []string) error { return nil }, fromLines)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	r := queue.Registration{Owner: queue.Owner{Kind: "disk", ID: "d"}, JobGroup: "notes"}
	if err := queues.PublishAndWait(ctx, r, []byte("nonsense")); err == nil {
		t.Error("it counts as handled")
	}
}

type otherArgs struct {
	N int `json:"n" help:"A number."`
}

func (otherArgs) JobName() string { return "other" }

type otherJob func(n []int) error

func (otherJob) Description() string { return "A test." }

func (j otherJob) Run(_ context.Context, a otherArgs) (string, error) { return "", j([]int{a.N}) }

func (j otherJob) RunBatch(_ context.Context, args []otherArgs) error {
	var n []int
	for _, a := range args {
		n = append(n, a.N)
	}
	return j(n)
}

// Messages of several jobs arrive together. Each job gets its own as a batch, and only
// the messages of the one that fails come back.
func TestJobsOfAGroupDontMix(t *testing.T) {
	d := dbtest.New(t)
	queues := newQueues(t, d, external{queue.NewMemory()})
	notes, numbers := make(chan int, 100), make(chan int, 100)
	var failed atomic.Bool
	groups := []Group{{Name: "group", Limit: 2, Jobs: []Handler{
		Handle(noteJob(func(_ context.Context, n []string) error { notes <- len(n); return nil }), Batch(10)),
		Handle(otherJob(func(n []int) error {
			if failed.CompareAndSwap(false, true) {
				return errors.New("it broke")
			}
			numbers <- len(n)
			return nil
		}), Batch(2)),
	}}}
	w := newWorkerWith(t, queues, d, newClock(noon), groups)
	for i := range 4 {
		for _, args := range []Args{noteArgs{"a"}, otherArgs{i}} {
			if err := w.jobs.Request(t.Context(), args); err != nil {
				t.Fatal(err)
			}
		}
	}
	start(t, w)
	for sum := 0; sum < 4; {
		n := <-numbers
		if n > 2 {
			t.Errorf("a batch of %d, more than the job takes", n)
		}
		sum += n
	}
	if n := <-notes; n != 4 {
		t.Errorf("a batch of %d notes, want all 4", n)
	}
	time.Sleep(50 * time.Millisecond)
	if len(notes) != 0 {
		t.Error("the notes were done again, because another job failed")
	}
}

// Before an update, a job was in a group that has another name now, or is gone, or
// that the job has left. What waited there is still done.
func TestMovingAJobLosesNothing(t *testing.T) {
	d := dbtest.New(t)
	queues := newQueues(t, d, external{queue.NewMemory()})
	got := make(chan string, 10)
	note := Handle(noteJob(func(_ context.Context, n []string) error { got <- n[0]; return nil }))
	timed := hourly(func(context.Context) error { got <- "timed"; return nil })
	old := newWorkerWith(t, queues, d, newClock(noon), []Group{
		{Name: "renamed", Limit: 1, Jobs: []Handler{note}}, {Name: "left", Limit: 1, Jobs: []Handler{timed}},
	})
	if err := old.jobs.Request(t.Context(), noteArgs{"note"}); err != nil {
		t.Fatal(err)
	}
	if err := old.plan(t.Context(), old.jobs.jobs["test"], &due{}); err != nil {
		t.Fatal(err)
	}
	start(t, newWorkerWith(t, queues, d, newClock(noon), []Group{{Name: "new", Limit: 1, Jobs: []Handler{note, timed}}, {Name: "left", Limit: 1}}))
	var all []string
	for range 2 {
		select {
		case what := <-got:
			all = append(all, what)
		case <-time.After(10 * time.Second):
			t.Fatalf("only %q was done", all)
		}
	}
	slices.Sort(all)
	if !slices.Equal(all, []string{"note", "timed"}) {
		t.Errorf("done: %q", all)
	}
}

// A job that only a newer version has is left for its worker, and holds up nothing.
func TestAJobOfANewerVersionStays(t *testing.T) {
	d := dbtest.New(t)
	queues := newQueues(t, d, external{queue.NewMemory()})
	jobs, _ := startNotes(t, queues, d, 1, func(context.Context, []string) error { return nil })
	answered := make(chan error, 1)
	go func() {
		answered <- queues.PublishAndWait(context.Background(), jobs.groups[0].queue(), []byte(`{"job":"newer","args":{}}`))
	}()
	requestAndWait(t, jobs, "b")
	select {
	case err := <-answered:
		if !errors.Is(err, queue.ErrDropped) {
			t.Errorf("it counts as handled: %v", err)
		}
	case <-time.After(50 * time.Millisecond):
	}
}

// Of a batch that failed in part, only that part comes back.
func TestABatchCanFailInPart(t *testing.T) {
	batches, release := make(chan []string, 10), make(chan struct{})
	var failed atomic.Bool
	jobs, _ := startOwnNotes(t, 1, func(_ context.Context, notes []string) error {
		batches <- notes
		if notes[0] == "first" {
			<-release
			return nil
		}
		if failed.CompareAndSwap(false, true) {
			return fmt.Errorf("sending: %w", &Later{Which: map[int]time.Duration{1: time.Millisecond}, Err: errors.New("b broke")})
		}
		return nil
	}, Batch(3))
	if err := jobs.Request(t.Context(), noteArgs{"first"}); err != nil {
		t.Fatal(err)
	}
	<-batches
	for _, text := range []string{"a", "b", "c"} { // they pile up meanwhile
		if err := jobs.Request(t.Context(), noteArgs{text}); err != nil {
			t.Fatal(err)
		}
	}
	close(release)
	if got := <-batches; !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("the first batch is %v", got)
	}
	if got := <-batches; !slices.Equal(got, []string{"b"}) {
		t.Errorf("%v came back", got)
	}
	time.Sleep(50 * time.Millisecond)
	if len(batches) != 0 {
		t.Errorf("%v came back too", <-batches)
	}
}

func TestAnEndlessGroupNeverGivesUp(t *testing.T) {
	d := dbtest.New(t)
	var runs atomic.Int32
	done := make(chan struct{})
	job := noteJob(func(context.Context, []string) error {
		if runs.Add(1) <= queue.MaxAttempts+3 {
			return &Later{Which: map[int]time.Duration{0: time.Millisecond}, Err: errors.New("it is still broken")}
		}
		close(done)
		return nil
	})
	w := newWorkerWith(t, newQueues(t, d, external{queue.NewMemory()}), d, newClock(noon),
		[]Group{{Name: "notes", Limit: 1, Endless: true, Jobs: []Handler{Handle(job)}}})
	if err := w.jobs.Request(t.Context(), noteArgs{"a"}); err != nil {
		t.Fatal(err)
	}
	start(t, w)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Errorf("tried %d times", runs.Load())
	}
}
