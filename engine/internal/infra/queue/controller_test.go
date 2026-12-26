package queue

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/apperr"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/driver"
	"platrium/internal/secrets"
)

// testDriver has queues that must be created before anything else, as those of a
// service must.
type testDriver struct {
	shareable bool
	problem   string

	mu      sync.Mutex
	down    error
	memory  *Memory
	created []string
}

func newTestDriver(shareable bool) *testDriver {
	return &testDriver{shareable: shareable, memory: NewMemory()}
}

func (d *testDriver) Shareable() bool { return d.shareable }

func (d *testDriver) Check() []string {
	if d.problem != "" {
		return []string{d.problem}
	}
	return nil
}

func (d *testDriver) Open(context.Context) (Broker, error) { return d, nil }

func (d *testDriver) Queue(name string) Queue {
	return testQueue{Queue: d.memory.Queue(name), d: d, name: name}
}

// External has queues with a "url".
func (d *testDriver) External(a Attributes) (Queue, error) {
	if a["url"] == "" || len(a) != 1 {
		return nil, errors.New("it needs a url and nothing else")
	}
	return d.memory.Queue(a["url"]), nil
}

type testQueue struct {
	Queue
	d    *testDriver
	name string
}

func (q testQueue) Create(context.Context) (Attributes, error) {
	q.d.mu.Lock()
	defer q.d.mu.Unlock()
	if q.d.down == nil {
		q.d.created = append(q.d.created, q.name)
	}
	return Attributes{"url": "https://ours/" + q.name}, q.d.down
}

func (q testQueue) Publish(ctx context.Context, body []byte) error {
	q.d.mu.Lock()
	exists := slices.Contains(q.d.created, q.name)
	q.d.mu.Unlock()
	if !exists {
		return errors.New("there is no such queue")
	}
	return q.Queue.Publish(ctx, body)
}

func newController(t *testing.T, d *db.DB, b Backends) *Controller {
	t.Helper()
	c, err := NewController(t.Context(), d, secrets.New("test"), "c1", b)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func list(t *testing.T, c *Controller) []Registration {
	t.Helper()
	rows, err := c.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var out []Registration
	for _, r := range rows {
		out = append(out, r.Registration)
	}
	return out
}

func same(a, b []Registration) bool { return slices.EqualFunc(a, b, Registration.Equal) }

// requests is a queue of ours.
func requests(job string) Registration {
	return Registration{Owner: Owner{"job", job}, Purpose: "requests", JobGroup: job}
}

// events is a queue of somebody else.
func events(driver, id string) Registration {
	return Registration{
		Owner: Owner{"bucket", id}, Purpose: "events", JobGroup: "note",
		External: true, Driver: driver, Attributes: Attributes{"url": "https://" + id},
	}
}

func TestPublishMakesTheQueueFirst(t *testing.T) {
	d := dbtest.New(t)
	drv := newTestDriver(true)
	b := Backends{Own: "own", Clustered: true, Drivers: map[string]driver.Driver[Broker]{"own": drv}}
	thumbnails := requests("thumbnail")

	// Several engines, each with many first messages at once.
	var wg sync.WaitGroup
	for range 4 {
		c := newController(t, d, b)
		for range 5 {
			wg.Go(func() {
				if err := c.Publish(t.Context(), thumbnails, []byte("a")); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	registered := requests("thumbnail")
	registered.Driver, registered.Attributes = "own", Attributes{"url": "https://ours/platrium-c1-job_thumbnail_requests"}
	want := []Registration{registered}
	c := newController(t, d, b)
	if got := list(t, c); !same(got, want) {
		t.Errorf("registered %+v", got)
	}
	if slices.ContainsFunc(drv.created, func(name string) bool { return name != "platrium-c1-job_thumbnail_requests" }) {
		t.Errorf("created %q", drv.created)
	}
	q, err := c.Open(t.Context(), want[0])
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if msgs, err := q.Receive(ctx, 100, time.Minute); err != nil || len(msgs) != 20 {
		t.Errorf("%d messages, %v", len(msgs), err)
	}
}

func TestPublishFailsUntilTheQueueCanBeMade(t *testing.T) {
	drv := newTestDriver(true)
	drv.down = errors.New("not allowed")
	c := newController(t, dbtest.New(t), Backends{Own: "own", Drivers: map[string]driver.Driver[Broker]{"own": drv}})
	r := requests("thumbnail")
	if err := c.Publish(t.Context(), r, []byte("a")); !errors.Is(err, drv.down) {
		t.Errorf("got %v", err)
	}
	if got := list(t, c); len(got) != 0 {
		t.Errorf("registered %+v, which doesn't exist", got)
	}
	drv.down = nil
	if err := c.Publish(t.Context(), r, []byte("a")); err != nil {
		t.Error(err)
	}
}

// After the first message, publishing doesn't need the database.
func TestPublishRemembersTheQueue(t *testing.T) {
	d, statements := dbtest.NewCounting(t)
	c := newController(t, d, Config{Broker: "memory"}.Backends(false))
	r := requests("thumbnail")
	for i := range 3 {
		if i == 1 {
			statements.Reset()
		}
		if err := c.Publish(t.Context(), r, []byte("a")); err != nil {
			t.Fatal(err)
		}
	}
	if n := statements.Statements(); n != 0 {
		t.Errorf("%d statements", n)
	}
}

func TestRegisterAgain(t *testing.T) {
	c := newController(t, dbtest.New(t), Backends{Own: "memory", Drivers: map[string]driver.Driver[Broker]{
		"memory": memoryDriver{}, "events": newTestDriver(true),
	}})
	r := events("events", "b1")
	changes := func(what string, want bool, do func() error) {
		t.Helper()
		changed := c.Changed()
		if err := do(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		got := false
		select {
		case <-changed:
			got = true
		default:
		}
		if got != want {
			t.Errorf("%s: changed %v, want %v", what, got, want)
		}
	}
	register := func() error { return c.Register(t.Context(), r) }
	changes("new", true, register)
	changes("the same", false, register)
	r.Attributes = Attributes{"url": "https://two"}
	changes("another url", true, register)
	if got := list(t, c); !same(got, []Registration{r}) {
		t.Errorf("registered %+v", got)
	}
	changes("removed", true, func() error { return c.Unregister(t.Context(), r.Owner, r.Purpose) })
	if got := list(t, c); len(got) != 0 {
		t.Errorf("left %+v", got)
	}
}

func TestControllerRefuses(t *testing.T) {
	b := Backends{Own: "own", Clustered: true, Drivers: map[string]driver.Driver[Broker]{"own": newTestDriver(true), "alone": newTestDriver(false)}}
	broken := newTestDriver(true)
	broken.problem = "EVENTS_REGION is not set."
	b.Drivers["broken"] = broken
	d := dbtest.New(t)
	c := newController(t, d, b)
	with := func(r Registration, change func(*Registration)) Registration { change(&r); return r }
	for want, r := range map[string]Registration{
		`"job_a b_requests" can't be the name`:        requests("a b"),
		`"job__requests" can't be the name`:           requests(""),
		"48 in all":                                   requests(strings.Repeat("a", 40)),
		`"Job_x_requests"`:                            with(requests("x"), func(r *Registration) { r.Owner.Kind = "Job" }),
		`"job_x_"`:                                    with(requests("x"), func(r *Registration) { r.Purpose = "" }),
		"can't be shared":                             events("alone", "y"),
		"unknown queue driver":                        events("other", "y"),
		"keys can't be chosen":                        with(requests("x"), func(r *Registration) { r.Driver = "alone" }),
		"driver, attributes and keys can't be chosen": with(requests("x"), func(r *Registration) { r.Attributes = Attributes{"url": "y"} }),
		"EVENTS_REGION":                               events("broken", "y"),
		"it needs a url":                              with(events("own", "y"), func(r *Registration) { r.Attributes = Attributes{"arn": "y"} }),
	} {
		if err := c.Register(t.Context(), r); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
	ours := requests("x")
	for want, publish := range map[string]func() error{
		"isn't ours":       func() error { return c.Publish(t.Context(), events("own", "y"), []byte("a")) },
		"has 0 bytes":      func() error { return c.Publish(t.Context(), ours, nil) },
		"has 262145 bytes": func() error { return c.PublishAndWait(t.Context(), ours, make([]byte, MaxBody+1)) },
		"not text":         func() error { return c.Publish(t.Context(), ours, []byte{0xff}) },
	} {
		if err := publish(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
	if got := list(t, c); len(got) != 0 {
		t.Errorf("registered %+v", got)
	}

	b.Own = "alone"
	if _, err := NewController(t.Context(), d, secrets.New("test"), "c1", b); err == nil {
		t.Error("a cluster can't work with queues that aren't shared")
	}
}

// What waits in the old queues is still read, unless it ended with its process.
func TestChangingTheDriver(t *testing.T) {
	d := dbtest.New(t)
	b := Backends{Own: "alone", Drivers: map[string]driver.Driver[Broker]{
		"alone": newTestDriver(false), "first": newTestDriver(true), "second": newTestDriver(true),
	}}
	theirs := events("alone", "b1")
	r := requests("thumbnail")
	var want []Registration
	for _, own := range []string{"alone", "first", "second"} {
		b.Own = own
		c := newController(t, d, b)
		if err := c.Publish(t.Context(), r, []byte("a")); err != nil {
			t.Fatal(err)
		}
		if own == "alone" {
			if err := c.Register(t.Context(), theirs); err != nil {
				t.Fatal(err)
			}
			want = append(want, theirs)
			continue
		}
		registered := r
		registered.Driver, registered.Attributes = own, Attributes{"url": "https://ours/platrium-c1-job_thumbnail_requests"}
		want = append(want, registered)
		if got := list(t, c); !same(got, want) {
			t.Errorf("with %s: %+v, want %+v", own, got, want)
		}
	}
}

// Two owners can spell the same name. The first one has it, and nobody's messages go
// to the wrong job.
func TestAQueueHasOneOwner(t *testing.T) {
	c := newController(t, dbtest.New(t), Backends{Own: "own", Drivers: map[string]driver.Driver[Broker]{"own": newTestDriver(true)}})
	first := Registration{Owner: Owner{"s3", "a"}, Purpose: "b_events", JobGroup: "one"}
	second := Registration{Owner: Owner{"s3", "a_b"}, Purpose: "events", JobGroup: "two"}
	if first.Name() != second.Name() {
		t.Fatal("the test needs the same name twice")
	}
	if err := c.Publish(t.Context(), first, []byte("a")); err != nil {
		t.Fatal(err)
	}
	if err := c.Register(t.Context(), second); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("registering: %v", err)
	}
	if err := c.Publish(t.Context(), second, []byte("a")); !errors.Is(err, apperr.ErrConflict) {
		t.Errorf("publishing: %v", err)
	}
	if err := c.Unregister(t.Context(), second.Owner, second.Purpose); err != nil {
		t.Fatal(err)
	}
	if got := list(t, c); len(got) != 1 || got[0].Owner != first.Owner || got[0].JobGroup != "one" {
		t.Errorf("registered %+v", got)
	}
}

// Together with the name of the installation, that is what a queue service allows.
func TestNamesFit(t *testing.T) {
	id := nanoid.Must()
	c, err := NewController(t.Context(), dbtest.New(t), secrets.New("test"), id, Config{Broker: "memory"}.Backends(false))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(c.prefix) + maxName; n > 80 {
		t.Errorf("a name can have %d characters", n)
	}
	r := Registration{Owner: Owner{"attachedfs", id}, Purpose: "storage_events"}
	if err := c.Register(t.Context(), r); err != nil {
		t.Error(err)
	}
}
