package notifications

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"platrium/internal/infra/livebus"
)

func start(t *testing.T, bus livebus.Bus) *Broker {
	t.Helper()
	b := NewBroker(bus, nil)
	if err := b.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	return b
}

func expect(t *testing.T, f *Follower, want ...string) {
	t.Helper()
	got := map[string]bool{}
	for end := time.After(5 * time.Second); len(got) < len(want); {
		select {
		case <-f.Changed():
			maps.Copy(got, f.Take())
		case <-end:
			t.Fatalf("heard of %v, want %v", got, want)
		}
	}
	if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, want) {
		t.Errorf("heard of %v, want %v", keys, want)
	}
}

func quiet(t *testing.T, f *Follower) {
	t.Helper()
	select {
	case <-f.Changed():
		t.Errorf("heard of %v", f.Take())
	case <-time.After(50 * time.Millisecond):
	}
}

func TestEveryEngineHears(t *testing.T) {
	bus := livebus.NewMemory()
	one, two := start(t, bus), start(t, bus)
	here, there, other := one.Follow([]string{"a", "b"}), two.Follow([]string{"a"}), two.Follow([]string{"c"})
	one.Publish(&DriveChanged{DriveID: "a", Generation: 1})
	expect(t, here, "a")
	expect(t, there, "a")
	quiet(t, other)

	there.Stop()
	one.Publish(&DriveChanged{DriveID: "a", Generation: 2})
	expect(t, here, "a")
	quiet(t, there)
	here.Stop()
	other.Stop()
	if len(one.followers)+len(two.followers) != 0 {
		t.Error("someone is still followed")
	}
}

// broken is a bus that hangs until it is told to work.
type broken struct {
	livebus.Bus
	works chan struct{}
	mu    sync.Mutex
	sent  atomic.Int64
}

func (b *broken) Publish(ctx context.Context, msg []byte) error {
	b.mu.Lock()
	b.sent.Add(1)
	b.mu.Unlock()
	select {
	case <-b.works:
		return b.Bus.Publish(ctx, msg)
	case <-ctx.Done():
		return errors.New("no answer")
	}
}

func TestASlowBusHoldsNobodyUp(t *testing.T) {
	bus := &broken{Bus: livebus.NewMemory(), works: make(chan struct{})}
	b := start(t, bus)
	f := b.Follow([]string{"a", "b"})
	began := time.Now()
	for i := range 1000 {
		b.Publish(&DriveChanged{DriveID: "a", Generation: int64(i)})
		b.Publish(&DriveChanged{DriveID: "b", Generation: int64(i)})
	}
	if took := time.Since(began); took > time.Second {
		t.Errorf("publishing took %v", took)
	}
	close(bus.works)
	expect(t, f, "a", "b")
	time.Sleep(50 * time.Millisecond)
	if bus.sent.Load() > 6 {
		t.Errorf("a burst became %d messages", bus.sent.Load())
	}
}

func TestTheNewestStays(t *testing.T) {
	o := newOutbox("test", 0, nil)
	for _, g := range []int64{3, 5, 4} {
		o.put(&DriveChanged{DriveID: "a", Generation: g})
	}
	if _, v := o.waiting[subject{TypeDriveChanged, "a"}].Subject(); v != 5 {
		t.Errorf("version %d waits", v)
	}
}

func TestAfterMissingMessagesEverythingIsLookedAt(t *testing.T) {
	b := start(t, livebus.NewMemory())
	f := b.Follow([]string{"a", "b"})
	b.missed()
	expect(t, f, "a", "b")
}

func TestUnknownMessagesAreIgnored(t *testing.T) {
	b := start(t, livebus.NewMemory())
	f := b.Follow([]string{"a"})
	for _, msg := range []string{"", "nonsense", `{"type":"LATER","data":{}}`, `{"type":"DRIVE_CHANGED","data":7}`} {
		b.hear([]byte(msg))
	}
	quiet(t, f)
}

func TestEveryTypeSurvivesTheTrip(t *testing.T) {
	for kind, build := range types {
		n := build()
		if n.Type() != kind {
			t.Errorf("%s says it is %s", kind, n.Type())
		}
		m, err := Pack(n)
		if err != nil {
			t.Fatal(err)
		}
		back, err := m.Unpack()
		if err != nil || fmt.Sprint(back) != fmt.Sprint(n) {
			t.Errorf("%s came back as %v, %v", kind, back, err)
		}
	}
}
