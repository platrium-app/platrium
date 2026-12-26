package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent/devicepushtarget"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/drivefollower"
	"platrium/internal/infra/devicepush"
	"platrium/internal/notifications"
	"platrium/internal/worker"
)

// fakeSender remembers who it sent to, and fails as fail says.
type fakeSender struct {
	mu   sync.Mutex
	sent []string
	fail func(token string) error
}

func (*fakeSender) Transports() []devicepush.Transport {
	return []devicepush.Transport{devicepush.APNS, devicepush.FCM}
}

func (f *fakeSender) Send(_ context.Context, to devicepush.Target, p devicepush.Push) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		if err := f.fail(to.Token); err != nil {
			return err
		}
	}
	f.sent = append(f.sent, to.Token)
	return nil
}

func (f *fakeSender) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sent
	f.sent = nil
	slices.Sort(out)
	return out
}

func driveChanged(t *testing.T, id string, generation int64) notifications.Message {
	t.Helper()
	m, err := notifications.Pack(&notifications.DriveChanged{DriveID: id, Generation: generation})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

type pushEnv struct {
	*env
	devices *notifications.Devices
	sender  *fakeSender
	job     *PushNotifications
	again   []notifications.Notification
	driveID string
	at      int64
}

func newPushEnv(t *testing.T) *pushEnv {
	e := &pushEnv{env: newEnv(t), sender: &fakeSender{}}
	e.devices = notifications.NewDevices(e.DB, func(n notifications.Notification) { e.again = append(e.again, n) })
	e.job = &PushNotifications{Devices: e.devices, Sender: e.sender}
	d := e.DB.Drive.Query().Where(drive.TenantID(e.user.TenantID)).FirstX(t.Context())
	e.driveID, e.at = d.ID, d.Generation
	return e
}

// device makes a device that knows the drive as it is now.
func (e *pushEnv) device(t *testing.T, name string, targets ...devicepush.Target) string {
	t.Helper()
	id := e.DB.Device.Create().SetTenantID(e.user.TenantID).SetUserID(e.user.UserID).SetName(name).SetPlatform("IOS").SaveX(t.Context()).ID
	for _, to := range targets {
		if err := e.devices.SetTarget(t.Context(), id, to); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.devices.Follows(t.Context(), id, map[string]int64{e.driveID: e.at}); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *pushEnv) change(t *testing.T, generation int64) error {
	t.Helper()
	return e.job.RunBatch(t.Context(), []notifications.Message{driveChanged(t, e.driveID, generation)})
}

func (e *pushEnv) expect(t *testing.T, what string, want ...string) {
	t.Helper()
	if got := e.sender.take(); !slices.Equal(got, want) {
		t.Errorf("%s: pushed to %v, want %v", what, got, want)
	}
}

func TestPushReachesWhoIsBehind(t *testing.T) {
	e := newPushEnv(t)
	ctx := t.Context()
	phone := e.device(t, "phone",
		devicepush.Target{Transport: devicepush.APNS, Purpose: devicepush.App, Token: "phone-app"},
		devicepush.Target{Transport: devicepush.APNS, Purpose: devicepush.FileProvider, Token: "phone-files", Domain: "a"})
	android := e.device(t, "android", devicepush.Target{Transport: devicepush.FCM, Purpose: devicepush.App, Token: "android"})
	e.device(t, "nothing to push to")

	if err := e.change(t, e.at); err != nil {
		t.Fatal(err)
	}
	e.expect(t, "everybody knows it")

	// The app on Apple's systems looks when it opens, so only Files is woken.
	if err := e.change(t, e.at+1); err != nil {
		t.Fatal(err)
	}
	e.expect(t, "a change", "android", "phone-files")
	if err := e.change(t, e.at+2); err != nil {
		t.Fatal(err)
	}
	e.expect(t, "both were told and didn't look yet")

	// The phone read, but what it read is older than the drive is now.
	gen := e.at + 2
	if err := e.DB.Drive.UpdateOneID(e.driveID).SetGeneration(gen + 1).Exec(db.Unguarded(ctx)); err != nil {
		t.Fatal(err)
	}
	if err := e.devices.Read(ctx, phone, e.driveID, gen); err != nil {
		t.Fatal(err)
	}
	want := []notifications.Notification{&notifications.DriveChanged{DriveID: e.driveID, Generation: gen + 1}}
	if !reflect.DeepEqual(e.again, want) {
		t.Errorf("asked again for %+v", e.again)
	}
	if err := e.change(t, gen+1); err != nil {
		t.Fatal(err)
	}
	e.expect(t, "only the phone looked since", "phone-files")

	// Somebody who can't see the drive any more is forgotten, and so is a deleted device.
	if err := e.devices.Follows(ctx, android, nil); err != nil {
		t.Fatal(err)
	}
	e.DB.Device.DeleteOneID(phone).ExecX(ctx)
	if n := e.DB.DriveFollower.Query().Where(drivefollower.HasDeviceWith()).CountX(ctx); n != 1 {
		t.Errorf("%d followers are left", n)
	}
	if n := e.DB.DevicepushTarget.Query().CountX(ctx); n != 1 {
		t.Errorf("%d targets are left", n)
	}
}

func TestPushFailures(t *testing.T) {
	defer func(old []time.Duration) { pushPauses = old }(pushPauses)
	pushPauses = []time.Duration{time.Millisecond, time.Millisecond}
	e := newPushEnv(t)
	for _, name := range []string{"works", "busy", "broken", "gone"} {
		e.device(t, name, devicepush.Target{Transport: devicepush.FCM, Purpose: devicepush.App, Token: name})
	}
	busy := 0
	e.sender.fail = func(token string) error {
		switch token {
		case "busy":
			if busy++; busy < 3 {
				return errors.New("busy")
			}
		case "broken":
			return errors.New("broken")
		case "gone":
			return fmt.Errorf("%w (test)", devicepush.ErrGone)
		}
		return nil
	}
	if err := e.change(t, e.at+1); err != nil {
		t.Errorf("the queue would repeat it: %v", err)
	}
	e.expect(t, "a change", "busy", "works")
	if e.DB.DevicepushTarget.Query().Where(devicepushtarget.Token("gone")).ExistX(t.Context()) {
		t.Error("kept a token that is gone")
	}

	// Who got nothing isn't taken for told.
	e.sender.fail = nil
	if err := e.change(t, e.at+2); err != nil {
		t.Error(err)
	}
	e.expect(t, "the next change", "broken")
}

func TestPushKeepsTheNewest(t *testing.T) {
	e := newPushEnv(t)
	e.device(t, "a", devicepush.Target{Transport: devicepush.FCM, Purpose: devicepush.App, Token: "a"})
	err := e.job.RunBatch(t.Context(), []notifications.Message{
		driveChanged(t, e.driveID, e.at+2), driveChanged(t, e.driveID, e.at+1), driveChanged(t, "gone", 5), driveChanged(t, e.driveID, e.at+2),
	})
	if err != nil {
		t.Fatal(err)
	}
	e.expect(t, "a batch", "a")
	if f := e.DB.DriveFollower.Query().OnlyX(t.Context()); f.Pushed != e.at+2 || f.PushedAt == nil {
		t.Errorf("follower: %+v", f)
	}
}

func TestPushTestAndSignInAgain(t *testing.T) {
	e := newPushEnv(t)
	e.device(t, "before", devicepush.Target{Transport: devicepush.APNS, Purpose: devicepush.App, Token: "same"})
	id := e.device(t, "after", devicepush.Target{Transport: devicepush.APNS, Purpose: devicepush.App, Token: "same"})
	if n := e.DB.DevicepushTarget.Query().CountX(t.Context()); n != 1 {
		t.Errorf("the token is saved %d times", n)
	}
	m, _ := notifications.Pack(&notifications.Test{DeviceID: id})
	if err := e.job.RunBatch(t.Context(), []notifications.Message{m}); err != nil {
		t.Fatal(err)
	}
	e.expect(t, "a test", "same")
}

// A request goes through a queue, and nonsense is refused before it gets to the job.
func TestPushThroughTheQueue(t *testing.T) {
	e := newPushEnv(t)
	e.device(t, "a", devicepush.Target{Transport: devicepush.FCM, Purpose: devicepush.App, Token: "a"})
	jobs, err := worker.NewJobController(e.DB, e.queues, []worker.Group{{Name: "notifications", Limit: 1, Jobs: []worker.Handler{worker.Handle(e.job, worker.Batch(pushBatch))}}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); worker.New(jobs).Run(ctx) }()
	defer func() { stop(); <-done }()
	if err := jobs.RequestAndWait(ctx, driveChanged(t, e.driveID, e.at+1)); err != nil {
		t.Fatal(err)
	}
	e.expect(t, "a request", "a")

	bad := notifications.Message{Type: "PIGEON", Data: json.RawMessage(`{}`)}
	if err := bad.Check(); err == nil {
		t.Error("accepted an unknown type")
	}
}
