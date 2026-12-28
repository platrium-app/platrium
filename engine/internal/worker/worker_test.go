package worker

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/queue"
)

type testArgs struct{}

func (testArgs) JobName() string { return "test" }

type testJob func(ctx context.Context) error

func (testJob) Description() string { return "A test." }

func (j testJob) Run(ctx context.Context, _ testArgs) (string, error) { return "It ran.", j(ctx) }

func hourly(run testJob) Handler { return Handle(run, Every(time.Hour, testArgs{})) }

// clock is a time that only moves when a test says so.
type clock struct{ t atomic.Pointer[time.Time] }

func newClock(at time.Time) *clock {
	c := &clock{}
	c.t.Store(&at)
	return c
}

func (c *clock) now() time.Time { return *c.t.Load() }

func (c *clock) add(d time.Duration) {
	t := c.now().Add(d)
	c.t.Store(&t)
}

var noon = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

// one is a group with these jobs, which one worker runs one after another.
func one(handlers ...Handler) []Group { return []Group{{Name: "group", Limit: 1, Jobs: handlers}} }

func newWorker(t *testing.T, d *db.DB, c *clock, handlers ...Handler) *Worker {
	t.Helper()
	return newWorkerWith(t, newQueues(t, d, external{queue.NewMemory()}), d, c, one(handlers...))
}

// newWorkerWith returns a worker that shares its queues with others.
func newWorkerWith(t *testing.T, queues *queue.Controller, d *db.DB, c *clock, groups []Group) *Worker {
	t.Helper()
	jobs, err := NewJobController(d, queues, groups)
	if err != nil {
		t.Fatal(err)
	}
	jobs.now = c.now
	w := New(jobs)
	w.now, w.check, w.minRetry = c.now, 5*time.Millisecond, 5*time.Millisecond
	return w
}

// start runs a worker until the test ends or stop is called, which waits for it.
func start(t *testing.T, w *Worker) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Run(ctx)
	}()
	stop = func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("the worker didn't stop")
		}
	}
	t.Cleanup(stop)
	return stop
}

// plan marks the run of a planned time as waiting, and returns its ID.
func (w *Worker) mustPlan(t *testing.T, planned time.Time) string {
	t.Helper()
	id, err := w.jobs.wait(context.Background(), "test", []byte(`{}`), &planned)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (w *Worker) mustBegin(t *testing.T, runID string) bool {
	t.Helper()
	ok, err := w.begin(context.Background(), "test", runID)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

// row returns what is saved about the job, which is nothing before its first run.
func row(t *testing.T, d *db.DB) *ent.ScheduledJob {
	t.Helper()
	r, err := d.ScheduledJob.Get(context.Background(), "test")
	if ent.IsNotFound(err) {
		return &ent.ScheduledJob{}
	}
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting: %s", what)
		}
	}
}

func TestJobControllerRefuses(t *testing.T) {
	nop := testJob(func(context.Context) error { return nil })
	note := noteJob(nil)
	for want, groups := range map[string][]Group{
		"two jobs":              one(hourly(nop), hourly(nop)),
		"two jobs are":          {{Name: "a", Limit: 1, Jobs: []Handler{hourly(nop)}}, {Name: "b", Limit: 1, Jobs: []Handler{hourly(nop)}}},
		"two job groups":        {{Name: "a", Limit: 1}, {Name: "a", Limit: 1}},
		"name of a job group":   {{Name: "A group", Limit: 1}},
		"limit of the job":      {{Name: "a"}},
		"can only have one":     one(hourly(nop), Handle(note, fromLines)),
		"can't be the name":     one(Handle(argJob[badName](nil), Every(time.Hour, badName{}))),
		"no interval":           one(Handle(nop, Every(0, testArgs{}))),
		"of another job":        one(Handle(nop, Every(time.Hour, noteArgs{}))),
		"don't work with it":    one(Handle(nop, Every(time.Hour, testArgs{}), Batch(2))),
		"at least 1":            one(Handle(nop, Batch(0))),
		"no RunBatch":           one(Handle(nop, Batch(2))),
		"reads messages as the": one(Handle(nop, fromLines)),
	} {
		if _, err := NewJobController(nil, nil, groups); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}

// Many workers want the same planned time at the same moment. One gets it, the
// first time ever as well as later.
func TestOneWorkerPerPlannedTime(t *testing.T) {
	d := dbtest.New(t)
	c := newClock(noon)
	for hour := range 5 {
		planned := noon.Add(time.Duration(hour) * time.Hour)
		c.add(time.Hour)
		var won atomic.Int32
		var wg sync.WaitGroup
		for range 8 {
			w := newWorker(t, d, c)
			wg.Go(func() {
				// A deadlock or a busy database is an error, after which a worker tries again.
				for range 100 {
					id, err := w.jobs.wait(context.Background(), "test", []byte(`{}`), &planned)
					if err == nil {
						if id != "" {
							won.Add(1)
						}
						return
					}
					time.Sleep(5 * time.Millisecond)
				}
				t.Error("planning kept failing")
			})
		}
		wg.Wait()
		if won.Load() != 1 {
			t.Fatalf("hour %d: %d workers won, want 1", hour, won.Load())
		}
		if r := row(t, d); r.PlannedAt == nil || !r.PlannedAt.Equal(planned) {
			t.Errorf("planned at %v, want %v", r.PlannedAt, planned)
		}
	}
}

// The same with whole workers, over some hours.
func TestTwoWorkersRunOnce(t *testing.T) {
	d := dbtest.New(t)
	c := newClock(noon)
	var runs atomic.Int32
	s := one(hourly(func(context.Context) error { runs.Add(1); return nil }))
	queues := newQueues(t, d, external{queue.NewMemory()})
	start(t, newWorkerWith(t, queues, d, c, s))
	start(t, newWorkerWith(t, queues, d, c, s))
	for hour := int32(1); hour <= 4; hour++ {
		eventually(t, "the run", func() bool {
			return runs.Load() >= hour && row(t, d).RunningUntil == nil && row(t, d).FinishedAt != nil
		})
		time.Sleep(50 * time.Millisecond) // for the other worker to look
		if n := runs.Load(); n != hour {
			t.Fatalf("%d runs, want %d", n, hour)
		}
		c.add(time.Hour)
	}
}

// A worker that crashes says nothing. Its planned time isn't given out again, and
// the next one is, once the worker counts as gone.
func TestCrash(t *testing.T) {
	d := dbtest.New(t)
	c := newClock(noon)
	w := newWorker(t, d, c)
	if id := w.mustPlan(t, noon); !w.mustBegin(t, id) {
		t.Fatal("the first run didn't start")
	}
	next := noon.Add(time.Hour)
	if w.mustPlan(t, next) != "" {
		t.Error("the next run was planned while the first counts as running")
	}
	c.add(w.lease)
	if w.mustPlan(t, noon) != "" {
		t.Error("a planned time was given out twice")
	}
	if id := w.mustPlan(t, next); !w.mustBegin(t, id) {
		t.Error("the next run didn't start after a crash")
	}
}

func TestCatchUp(t *testing.T) {
	d := dbtest.New(t)
	c := newClock(noon.Add(10 * time.Minute))
	var runs atomic.Int32
	s := hourly(func(context.Context) error { runs.Add(1); return nil })
	runsAre := func(want int32) {
		t.Helper()
		eventually(t, "the run", func() bool { return runs.Load() >= want })
		time.Sleep(50 * time.Millisecond)
		if n := runs.Load(); n != want {
			t.Fatalf("%d runs, want %d", n, want)
		}
	}

	stop := start(t, newWorker(t, d, c, s))
	runsAre(1)
	stop()

	// A restart within the hour runs nothing.
	c.add(20 * time.Minute)
	stop = start(t, newWorker(t, d, c, s))
	runsAre(1)
	stop()

	// Five hours off is one run, for the latest hour.
	c.add(5 * time.Hour)
	start(t, newWorker(t, d, c, s))
	runsAre(2)
	if r := row(t, d); r.PlannedAt == nil || !r.PlannedAt.Equal(noon.Add(5*time.Hour)) {
		t.Errorf("planned at %v", r.PlannedAt)
	}
	c.add(time.Hour)
	runsAre(3)
}

func TestStop(t *testing.T) {
	d := dbtest.New(t)
	started := make(chan struct{})
	stop := start(t, newWorker(t, d, newClock(noon), hourly(func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})))
	<-started
	stop()
	if r := row(t, d); r.RunningUntil != nil || r.Error == nil || !strings.Contains(*r.Error, "shut down") {
		t.Errorf("after a stop: %v", r)
	}
}

// A run that takes longer than the lease keeps the job, and loses it to a worker
// that took it over all the same.
func TestLongRun(t *testing.T) {
	d := dbtest.New(t)
	c := newClock(noon)
	started, stopped := make(chan struct{}), make(chan struct{})
	w := newWorker(t, d, c, hourly(func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		close(stopped)
		return ctx.Err()
	}))
	w.lease = 60 * time.Millisecond
	stop := start(t, w)
	<-started

	c.add(time.Hour)
	eventually(t, "a sign of life", func() bool { return row(t, d).RunningUntil.After(c.now()) })
	if w.mustPlan(t, noon.Add(time.Hour)) != "" {
		t.Fatal("another run was planned while this one is alive")
	}

	if err := d.ScheduledJob.UpdateOneID("test").SetRunID("another").Exec(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the run went on after another worker took over")
	}
	stop()
	if r := row(t, d); *r.RunID != "another" || r.Error != nil || r.FinishedAt != nil {
		t.Errorf("the old run wrote about the new one: %v", r)
	}
}

func TestFailures(t *testing.T) {
	d := dbtest.New(t)
	c := newClock(noon)
	results := []func() error{
		func() error { return errors.New("no luck\x00\xff " + strings.Repeat("é", maxText)) },
		func() error { panic("oh no") },
		func() error { return nil },
	}
	var runs atomic.Int32
	start(t, newWorker(t, d, c, hourly(func(context.Context) error { return results[runs.Add(1)-1]() })))
	for i, want := range []string{"no luck", "panic: oh no", ""} {
		planned := noon.Add(time.Duration(i) * time.Hour)
		eventually(t, "the run to end", func() bool {
			r := row(t, d)
			return r.PlannedAt != nil && r.PlannedAt.Equal(planned) && r.WaitingRunID == nil && r.RunningUntil == nil
		})
		switch r := row(t, d); {
		case want == "" && r.Error != nil:
			t.Errorf("a success left the error %q", *r.Error)
		case want != "" && (r.Error == nil || !strings.Contains(*r.Error, want)):
			t.Errorf("got %v, want %q", r.Error, want)
		}
		c.add(time.Hour)
	}
}

func (w *Worker) status(t *testing.T) JobStatus {
	t.Helper()
	jobs, err := w.jobs.Jobs(context.Background())
	if err != nil || len(jobs) != 1 {
		t.Fatalf("jobs: %v %v", jobs, err)
	}
	return jobs[0]
}

func (w *Worker) request(t *testing.T) {
	t.Helper()
	if err := w.jobs.Request(context.Background(), testArgs{}); err != nil {
		t.Fatal(err)
	}
}

// Requests come before any run, during one, and after one.
func TestRequest(t *testing.T) {
	d := dbtest.New(t)
	c := newClock(noon.Add(time.Minute))
	runs, finish := atomic.Int32{}, make(chan struct{})
	s := hourly(func(context.Context) error { runs.Add(1); <-finish; return nil })
	w := newWorker(t, d, c, s)
	if got := w.status(t); got.State != JobNeverRan || got.Waiting || !got.NextAt.Equal(noon.Add(time.Hour)) {
		t.Errorf("before anything: %+v", got)
	}

	// Without a worker, a request waits. The run that is due anyway is the same one.
	w.request(t)
	if got := w.status(t); got.State != JobNeverRan || !got.Waiting {
		t.Errorf("requested: %+v", got)
	}
	start(t, w)
	eventually(t, "the first run", func() bool { return runs.Load() == 1 })
	if got := w.status(t); got.State != JobRunning || got.Waiting || got.FinishedAt != nil {
		t.Errorf("running: %+v", got)
	}

	// Two requests during a run are one more run after it.
	w.request(t)
	w.request(t)
	if got := w.status(t); got.State != JobRunning || !got.Waiting {
		t.Errorf("requested while it runs: %+v", got)
	}
	time.Sleep(50 * time.Millisecond)
	if runs.Load() != 1 {
		t.Fatal("the job ran twice at once")
	}
	finish <- struct{}{}
	eventually(t, "the second run", func() bool { return runs.Load() == 2 })
	finish <- struct{}{}
	eventually(t, "the end", func() bool { return w.status(t).State == JobSucceeded })
	time.Sleep(50 * time.Millisecond)
	if got := w.status(t); runs.Load() != 2 || got.Waiting || got.Result == nil || *got.Result != "It ran." || got.Error != nil {
		t.Errorf("after %d runs: %+v", runs.Load(), got)
	}

	// The planned time isn't used up by a request, nor moved.
	w.request(t)
	finish <- struct{}{}
	eventually(t, "the third run", func() bool { return runs.Load() == 3 && w.status(t).State == JobSucceeded })
	if r := row(t, d); r.PlannedAt != nil && !r.PlannedAt.Equal(noon) {
		t.Errorf("a request moved the planned time to %v", r.PlannedAt)
	}
}

// A request that one engine takes reaches a worker in another process, and only
// one of them.
func TestRequestReachesOtherWorkers(t *testing.T) {
	d := dbtest.New(t)
	c := newClock(noon)
	var runs atomic.Int32
	s := one(hourly(func(context.Context) error { runs.Add(1); return nil }))
	queues := newQueues(t, d, external{queue.NewMemory()})
	engine := newWorkerWith(t, queues, d, c, s) // never runs
	start(t, newWorkerWith(t, queues, d, c, s))
	start(t, newWorkerWith(t, queues, d, c, s))
	eventually(t, "the planned run", func() bool { return engine.status(t).State == JobSucceeded })
	for want := int32(2); want < 6; want++ {
		engine.request(t)
		eventually(t, "the requested run", func() bool {
			got := engine.status(t)
			return runs.Load() >= want && !got.Waiting && got.State == JobSucceeded
		})
		time.Sleep(30 * time.Millisecond)
		if n := runs.Load(); n != want {
			t.Fatalf("%d runs, want %d", n, want)
		}
	}
}

type badName struct{}

func (badName) JobName() string { return "Not a name" }

// argJob is a job with args of any kind.
type argJob[A Args] func(A)

func (argJob[A]) Description() string { return "A test." }

func (j argJob[A]) Run(_ context.Context, args A) (string, error) { j(args); return "", nil }

type realArgs struct {
	Name string  `json:"name" help:"A name."`
	Days int64   `json:"days,omitempty" help:"Some days."`
	Rate float64 `json:"rate,omitempty" help:"A rate."`
	Dry  bool    `json:"dry" help:"Change nothing."`
}

func (realArgs) JobName() string { return "test" }

type (
	noHelp struct {
		A string `json:"a"`
	}
	noName struct {
		A string `help:"x"`
	}
	listArg struct {
		A []string `json:"a" help:"x"`
	}
	embedded struct{ testArgs }
)

func (noHelp) JobName() string  { return "test" }
func (noName) JobName() string  { return "test" }
func (listArg) JobName() string { return "test" }

func TestArgsThatCantBeAskedFor(t *testing.T) {
	for want, s := range map[string]Handler{
		"no help":       Handle(argJob[noHelp](nil), Every(time.Hour, noHelp{})),
		"no name":       Handle(argJob[noName](nil), Every(time.Hour, noName{})),
		"is a []string": Handle(argJob[listArg](nil), Every(time.Hour, listArg{})),
		"testArgs":      Handle(argJob[embedded](nil), Every(time.Hour, embedded{})),
	} {
		if _, err := NewJobController(nil, nil, one(s)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
}

func TestRequestRefuses(t *testing.T) {
	d := dbtest.New(t)
	w := newWorker(t, d, newClock(noon), Handle(argJob[realArgs](nil), Every(time.Hour, realArgs{})))
	for raw, want := range map[string]string{
		`{"dry":true}`:                           "the arg name is missing",
		`{"name":null,"dry":true}`:               "the arg name is missing",
		`{"name":"x"}`:                           "the arg dry is missing",
		`{"name":1,"dry":true}`:                  "the arg name must be text",
		`{"name":"x","dry":"true"}`:              "the arg dry must be true or false",
		`{"name":"x","dry":true,"days":1.5}`:     "the arg days must be a whole number",
		`{"name":"x","dry":true,"rate":"1"}`:     "the arg rate must be a number",
		`{"name":"x","dry":true,"Name":"other"}`: `there is no arg "Name"`,
		`[]`:                                     "JSON object",
	} {
		err := w.jobs.RequestJSON(context.Background(), "test", []byte(raw))
		if !errors.Is(err, apperr.ErrInvalid) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", raw, err, want)
		}
	}
	if err := w.jobs.RequestJSON(context.Background(), "other", []byte(`{}`)); !errors.Is(err, apperr.ErrNotFound) {
		t.Errorf("an unknown job: %v", err)
	}
	if n := d.ScheduledJob.Query().CountX(context.Background()); n != 0 {
		t.Error("a refused request was saved")
	}
}

type jsonArgs struct {
	Data json.RawMessage `json:"data" help:"x"`
}

func (jsonArgs) JobName() string { return "test" }

func (a jsonArgs) Check() error {
	if string(a.Data) == `"bad"` {
		return errors.New("it is bad")
	}
	return nil
}

func TestJSONArgs(t *testing.T) {
	got, err := parseArgs[jsonArgs]([]byte(`{"data":{"a":[1]}}`))
	if err != nil || string(got.(jsonArgs).Data) != `{"a":[1]}` {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := parseArgs[jsonArgs]([]byte(`{"data":"bad"}`)); !errors.Is(err, apperr.ErrInvalid) || !strings.Contains(err.Error(), "it is bad") {
		t.Errorf("what Check refuses: %v", err)
	}
}

// A request brings its own args, and a planned run keeps those of the schedule.
func TestRequestWithArgs(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	c := newClock(noon)
	planned, asked := realArgs{Name: "planned"}, realArgs{Name: "Ä \" <b>", Days: 1 << 60, Rate: 0.1, Dry: true}
	got := make(chan realArgs, 10)
	w := newWorker(t, d, c, Handle(argJob[realArgs](func(a realArgs) { got <- a }), Every(time.Hour, planned)))
	next := func(want realArgs) {
		t.Helper()
		select {
		case a := <-got:
			if a != want {
				t.Fatalf("ran with %+v, want %+v", a, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no run")
		}
	}

	for range 2 { // the same request again is no other
		if err := w.jobs.Request(ctx, asked); err != nil {
			t.Fatal(err)
		}
	}
	other := asked
	other.Name = "ä \" <B>" // only the case differs
	if err := w.jobs.Request(ctx, other); err != nil {
		t.Fatal(err)
	}
	// The latest one takes the place of any other that waits. Here that is the planned
	// one, published before the worker starts to read the queue.
	if err := w.plan(ctx, w.jobs.jobs["test"], &due{}); err != nil {
		t.Fatal(err)
	}
	stop := start(t, w)
	next(planned)
	eventually(t, "the end", func() bool { s := w.status(t); return s.State == JobSucceeded && !s.Waiting })
	stop()
	if len(got) != 0 {
		t.Errorf("a run that was replaced went on with %+v", <-got)
	}
	start(t, w)
	if err := w.jobs.Request(ctx, asked); err != nil {
		t.Fatal(err)
	}
	next(asked)
	eventually(t, "the end", func() bool { s := w.status(t); return s.State == JobSucceeded && !s.Waiting })

	c.add(time.Hour)
	next(planned)
	time.Sleep(50 * time.Millisecond)
	if len(got) != 0 {
		t.Errorf("an extra run with %+v", <-got)
	}
}

// The message of a run can be lost, for example when a server with queues in memory
// restarts. Neither the next planned time nor a request has to wait for it.
func TestALostMessageBlocksNothing(t *testing.T) {
	d := dbtest.New(t)
	c := newClock(noon)
	var runs atomic.Int32
	w := newWorker(t, d, c, hourly(func(context.Context) error { runs.Add(1); return nil }))
	if w.mustPlan(t, noon) == "" { // and nobody publishes it
		t.Fatal("the run wasn't planned")
	}
	start(t, w)
	time.Sleep(50 * time.Millisecond)
	if got := w.status(t); runs.Load() != 0 || !got.Waiting {
		t.Fatalf("%d runs, %+v", runs.Load(), got)
	}
	w.request(t)
	eventually(t, "the requested run", func() bool { return runs.Load() == 1 && w.status(t).State == JobSucceeded })

	if _, err := w.jobs.wait(t.Context(), "test", []byte(`{"lost":true}`), nil); err != nil {
		t.Fatal(err)
	}
	c.add(time.Hour)
	eventually(t, "the planned run", func() bool { return runs.Load() == 2 && !w.status(t).Waiting })
}

// Of all messages, only those of the run that waits may start one, and just once.
func TestOnlyTheWaitingRunStarts(t *testing.T) {
	d := dbtest.New(t)
	c := newClock(noon)
	w := newWorker(t, d, c, hourly(nil))
	first := w.mustPlan(t, noon)
	again, err := w.jobs.wait(t.Context(), "test", []byte(`{}`), nil)
	if err != nil || again != first {
		t.Errorf("the same request got the run %q, %v, want %q", again, err, first)
	}
	second, err := w.jobs.wait(t.Context(), "test", []byte(`{"other":1}`), nil)
	if err != nil || second == first {
		t.Errorf("a request with other args got the run %q, %v", second, err)
	}
	if w.mustBegin(t, first) {
		t.Error("a run started that another took the place of")
	}
	if !w.mustBegin(t, second) || w.mustBegin(t, second) {
		t.Error("the waiting run must start once")
	}
}

// A long job and one that is wanted right away are in the same group.
func TestALongRunHoldsUpNobody(t *testing.T) {
	d := dbtest.New(t)
	started, finish := make(chan struct{}, 10), make(chan struct{})
	defer close(finish)
	long := hourly(func(context.Context) error { started <- struct{}{}; <-finish; return nil })
	notes := make(chan string, 10)
	short := Handle(noteJob(func(_ context.Context, n []string) error { notes <- n[0]; return nil }))
	w := newWorkerWith(t, newQueues(t, d, external{queue.NewMemory()}), d, newClock(noon), []Group{{Name: "group", Limit: 2, Jobs: []Handler{long, short}}})
	start(t, w)
	<-started
	w.request(t) // must not take the other place, nor start a second run
	w.request(t)
	for range 3 {
		if err := w.jobs.Request(t.Context(), noteArgs{"now"}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-notes:
		case <-time.After(10 * time.Second):
			t.Fatal("the short job had to wait")
		}
	}
	if len(started) != 0 {
		t.Error("the long job overlaps itself")
	}
	finish <- struct{}{}
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the request that came during the run was lost")
	}
}

func TestCrashedState(t *testing.T) {
	c := newClock(noon)
	w := newWorker(t, dbtest.New(t), c, hourly(nil))
	w.mustBegin(t, w.mustPlan(t, noon))
	w.request(t)
	waiting := *row(t, w.db).WaitingRunID
	if w.mustBegin(t, waiting) {
		t.Error("a request started a second run")
	}
	c.add(w.lease)
	if got := w.status(t); got.State != JobCrashed || !got.Waiting {
		t.Errorf("%+v", got)
	}
	if !w.mustBegin(t, waiting) {
		t.Error("the request didn't start after a crash")
	}
}
