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
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/driver"
	"platrium/internal/infra/queue"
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
func events(id, url, job string) queue.Registration {
	return queue.Registration{
		Owner: queue.Owner{Kind: "bucket", ID: id}, Purpose: "events", Job: job,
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
	c, err := queue.NewController(t.Context(), d, "c1", backends(e))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// startNotes runs a worker for one job, which gets its requests from a queue.
func startNotes(t *testing.T, queues *queue.Controller, d *db.DB, job noteJob, options ...Option) (jobs *JobController, stop func()) {
	t.Helper()
	jobs, err := NewJobController(d, queues, []Handler{Handle(job, options...)})
	if err != nil {
		t.Fatal(err)
	}
	w := New(jobs)
	w.check, w.messageLease, w.minRetry = 20*time.Millisecond, 60*time.Millisecond, 5*time.Millisecond
	w.finish = 500 * time.Millisecond
	return jobs, start(t, w)
}

func startOwnNotes(t *testing.T, job noteJob, options ...Option) (jobs *JobController, stop func()) {
	t.Helper()
	d := dbtest.New(t)
	return startNotes(t, newQueues(t, d, external{queue.NewMemory()}), d, job, options...)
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
	jobs, _ := startOwnNotes(t, func(_ context.Context, notes []string) error {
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
	jobs, _ := startOwnNotes(t, func(context.Context, []string) error {
		n := running.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		running.Add(-1)
		return nil
	}, Limit(3))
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
	jobs, _ := startOwnNotes(t, func(context.Context, []string) error {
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
	jobs, _ := startOwnNotes(t, func(context.Context, []string) error {
		runs.Add(1)
		time.Sleep(300 * time.Millisecond) // five times the lease
		return nil
	}, Limit(2)) // the other one is waiting for it
	requestAndWait(t, jobs, "a")
	if n := runs.Load(); n != 1 {
		t.Errorf("handled %d times", n)
	}
}

func TestStoppingLetsABatchFinish(t *testing.T) {
	started := make(chan struct{})
	jobs, stop := startOwnNotes(t, func(ctx context.Context, _ []string) error {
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
	early, err := NewJobController(d, queues, []Handler{Handle(noteJob(nil))})
	if err != nil {
		t.Fatal(err)
	}
	if err := early.Request(t.Context(), noteArgs{"early"}); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	startNotes(t, queues, d, func(_ context.Context, notes []string) error { got <- notes[0]; return nil })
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
	startNotes(t, newQueues(t, d, e), d, func(_ context.Context, got []string) error {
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
	r := events("b1", "https://b1", "note")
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

	// One for a job that only a newer version has.
	if err := other.Register(t.Context(), events("later", "https://later", "later")); err != nil {
		t.Fatal(err)
	}
	publish("https://later", "kept")

	if err := other.Unregister(t.Context(), r.Owner, r.Purpose); err != nil {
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
		msgs, err := e.Queue(address).Receive(ctx, 10, time.Minute)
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
	startNotes(t, queues, d, func(ctx context.Context, _ []string) error {
		close(started)
		select {
		case <-ctx.Done():
		case <-time.After(time.Second): // longer than a stopping worker would wait
		}
		ended <- ctx.Err()
		return ctx.Err()
	}, fromLines)
	if err := queues.Register(t.Context(), events("b", "b", "note")); err != nil {
		t.Fatal(err)
	}
	if err := e.Queue("b").Publish(t.Context(), []byte("a")); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := queues.Unregister(t.Context(), queue.Owner{Kind: "bucket", ID: "b"}, "events"); err != nil {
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
	jobs, _ := startNotes(t, queues, d, func(context.Context, []string) error { return nil }, Batch(5))
	answered := make(chan error, 1)
	go func() {
		answered <- queues.PublishAndWait(context.Background(), jobs.handlers[0].queue(), []byte(`{"text":"a","color":"red"}`))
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
	jobs, err := NewJobController(d, newQueues(t, d, external{queue.NewMemory()}), []Handler{Handle(noteJob(nil))})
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
	jobs, _ := startNotes(t, queues, d, func(context.Context, []string) error { return nil }, fromLines)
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
	startNotes(t, queues, d, func(context.Context, []string) error { return nil }, fromLines)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	r := queue.Registration{Owner: queue.Owner{Kind: "disk", ID: "d"}, Purpose: "events", Job: "note"}
	if err := queues.PublishAndWait(ctx, r, []byte("nonsense")); err == nil {
		t.Error("it counts as handled")
	}
}
