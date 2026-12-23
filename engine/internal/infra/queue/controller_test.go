package queue

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/driver"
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

type testQueue struct {
	Queue
	d    *testDriver
	name string
}

func (q testQueue) Create(context.Context) error {
	q.d.mu.Lock()
	defer q.d.mu.Unlock()
	if q.d.down == nil {
		q.d.created = append(q.d.created, q.name)
	}
	return q.d.down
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
	c, err := NewController(t.Context(), d, "c1", b)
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

func TestPublishMakesTheQueueFirst(t *testing.T) {
	d := dbtest.New(t)
	drv := newTestDriver(true)
	b := Backends{Own: "own", Clustered: true, Drivers: map[string]driver.Driver[Broker]{"own": drv}}
	thumbnails := Registration{Name: "thumbnail", Job: "thumbnail"}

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
	want := []Registration{{Name: "thumbnail", Driver: "own", Job: "thumbnail"}}
	c := newController(t, d, b)
	if got := list(t, c); !slices.Equal(got, want) {
		t.Errorf("registered %+v", got)
	}
	if slices.ContainsFunc(drv.created, func(name string) bool { return name != "platrium-c1-thumbnail" }) {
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
	r := Registration{Name: "thumbnail", Job: "thumbnail"}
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
	r := Registration{Name: "thumbnail", Job: "thumbnail"}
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
	r := Registration{Name: "storage_events_b", Driver: "events", Address: "https://one", Job: "confirm", Format: "f", SourceID: "b"}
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
	r.Address = "https://two"
	changes("another address", true, register)
	if got := list(t, c); !slices.Equal(got, []Registration{r}) {
		t.Errorf("registered %+v", got)
	}
	changes("removed", true, func() error { return c.Unregister(t.Context(), r.Name) })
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
	for want, r := range map[string]Registration{
		"can't be the name":    {Name: "Not-A-Name"},
		"can't be shared":      {Name: "x", Driver: "alone", Address: "y"},
		"unknown queue driver": {Name: "x", Driver: "other", Address: "y"},
		"no address":           {Name: "x", Driver: "alone"},
		"EVENTS_REGION":        {Name: "x", Driver: "broken", Address: "y"},
	} {
		if err := c.Register(t.Context(), r); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %q", err, want)
		}
	}
	ours := Registration{Name: "x"}
	for want, publish := range map[string]func() error{
		"isn't ours": func() error {
			return c.Publish(t.Context(), Registration{Name: "x", Driver: "own", Address: "y"}, []byte("a"))
		},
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
	if _, err := NewController(t.Context(), d, "c1", b); err == nil {
		t.Error("a cluster can't work with queues that aren't shared")
	}
}

// What waits in the old queues is still read, unless it ended with its process.
func TestChangingTheDriver(t *testing.T) {
	d := dbtest.New(t)
	b := Backends{Own: "alone", Drivers: map[string]driver.Driver[Broker]{
		"alone": newTestDriver(false), "first": newTestDriver(true), "second": newTestDriver(true),
	}}
	events := Registration{Name: "events", Driver: "alone", Address: "somewhere"}
	r := Registration{Name: "thumbnail", Job: "thumbnail"}
	var want []Registration
	for _, own := range []string{"alone", "first", "second"} {
		b.Own = own
		c := newController(t, d, b)
		if err := c.Publish(t.Context(), r, []byte("a")); err != nil {
			t.Fatal(err)
		}
		if own == "alone" {
			if err := c.Register(t.Context(), events); err != nil {
				t.Fatal(err)
			}
			want = append(want, events)
			continue
		}
		want = append(want, Registration{Name: r.Name, Driver: own, Job: r.Job})
		if got := list(t, c); !slices.Equal(got, want) {
			t.Errorf("with %s: %+v, want %+v", own, got, want)
		}
	}
}
