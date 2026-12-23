package worker

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/db/ent"
)

type testArgs struct{ name string }

func (a testArgs) JobName() string { return a.name }

type testJob func(ctx context.Context) error

func (j testJob) Run(ctx context.Context, _ testArgs) error { return j(ctx) }

func hourly(run testJob) Schedule { return Every(time.Hour, run, testArgs{"test"}) }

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

func newWorker(t *testing.T, d *db.DB, c *clock, schedules ...Schedule) *Worker {
	t.Helper()
	w, err := New(d, schedules)
	if err != nil {
		t.Fatal(err)
	}
	w.now, w.check = c.now, 5*time.Millisecond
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

func (w *Worker) mustClaim(t *testing.T, planned time.Time) bool {
	t.Helper()
	id, err := w.claim(context.Background(), "test", planned)
	if err != nil {
		t.Fatal(err)
	}
	return id != ""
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

func TestNewRefuses(t *testing.T) {
	nop := testJob(func(context.Context) error { return nil })
	for want, schedules := range map[string][]Schedule{
		"two jobs":    {hourly(nop), hourly(nop)},
		"can't be":    {Every(time.Hour, nop, testArgs{"Not a name"})},
		"no interval": {Every(0, nop, testArgs{"test"})},
	} {
		if _, err := New(nil, schedules); err == nil || !strings.Contains(err.Error(), want) {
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
					id, err := w.claim(context.Background(), "test", planned)
					if err == nil {
						if id != "" {
							won.Add(1)
						}
						return
					}
					time.Sleep(5 * time.Millisecond)
				}
				t.Error("claiming kept failing")
			})
		}
		wg.Wait()
		if won.Load() != 1 {
			t.Fatalf("hour %d: %d workers won, want 1", hour, won.Load())
		}
		if r := row(t, d); !r.PlannedAt.Equal(planned) {
			t.Errorf("planned at %v, want %v", r.PlannedAt, planned)
		}
	}
}

// The same with whole workers, over some hours.
func TestTwoWorkersRunOnce(t *testing.T) {
	d := dbtest.New(t)
	c := newClock(noon)
	var runs atomic.Int32
	s := hourly(func(context.Context) error { runs.Add(1); return nil })
	start(t, newWorker(t, d, c, s))
	start(t, newWorker(t, d, c, s))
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
	if !w.mustClaim(t, noon) {
		t.Fatal("the first claim failed")
	}
	next := noon.Add(time.Hour)
	if w.mustClaim(t, next) {
		t.Error("the next run started while the first counts as running")
	}
	c.add(w.lease)
	if w.mustClaim(t, noon) {
		t.Error("a planned time was given out twice")
	}
	if !w.mustClaim(t, next) {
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
	if r := row(t, d); !r.PlannedAt.Equal(noon.Add(5 * time.Hour)) {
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
	if w.mustClaim(t, noon.Add(time.Hour)) {
		t.Fatal("another run started while this one is alive")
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
	if r := row(t, d); r.RunID != "another" || r.Error != nil || r.FinishedAt != nil {
		t.Errorf("the old run wrote about the new one: %v", r)
	}
}

func TestFailures(t *testing.T) {
	d := dbtest.New(t)
	c := newClock(noon)
	results := []func() error{
		func() error { return errors.New("no luck\x00\xff " + strings.Repeat("é", maxError)) },
		func() error { panic("oh no") },
		func() error { return nil },
	}
	var runs atomic.Int32
	start(t, newWorker(t, d, c, hourly(func(context.Context) error { return results[runs.Add(1)-1]() })))
	for i, want := range []string{"no luck", "panic: oh no", ""} {
		planned := noon.Add(time.Duration(i) * time.Hour)
		eventually(t, "the run to end", func() bool {
			r := row(t, d)
			return r.PlannedAt.Equal(planned) && r.RunningUntil == nil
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
