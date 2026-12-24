package jobs

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"platrium/internal/infra/devicepush"
	"platrium/internal/notifications"
)

const (
	// pushBatch is how many notifications are looked at together.
	pushBatch = 100
	// pushesAtOnce is how many pushes are on their way at a time.
	pushesAtOnce = 32
	// pushTimeout is how long one notification may take for all its devices.
	pushTimeout = 2 * time.Minute
)

// pushPauses is how long to wait before each new try to send a push.
var pushPauses = []time.Duration{time.Second, 4 * time.Second}

// PushNotifications tells devices whose app isn't open that something happened. What
// each kind of notification is, who gets it and what they are sent is in the
// notifications package.
//
// Nobody has to rely on a push: apps look for changes when they open. So what still
// can't be sent after a few tries is dropped. Handing it back to the queue would repeat
// it for as long as a key is wrong, and show again what other devices got already.
type PushNotifications struct {
	Devices *notifications.Devices
	Sender  devicepush.Sender // nil if this server doesn't push
}

func (*PushNotifications) Description() string {
	return "Sends push notifications to the phones and computers of people."
}

func (j *PushNotifications) Run(ctx context.Context, m notifications.Message) (string, error) {
	return "", j.RunBatch(ctx, []notifications.Message{m})
}

func (j *PushNotifications) RunBatch(ctx context.Context, all []notifications.Message) error {
	if j.Sender == nil {
		return nil
	}
	latest, err := notifications.Latest(all)
	failed := []error{err}
	for _, n := range latest {
		if err := j.push(ctx, n); err != nil {
			failed = append(failed, fmt.Errorf("%s: %w", n.Type(), err))
		}
	}
	return errors.Join(failed...)
}

// push sends one notification to everyone it is for. It only returns errors of the
// database, after which it runs again.
func (j *PushNotifications) push(ctx context.Context, n notifications.Notification) error {
	recipients, err := n.Recipients(ctx, j.Devices)
	if err != nil {
		return err
	}
	inTime, cancel := context.WithTimeout(ctx, pushTimeout)
	defer cancel()
	var (
		sending sync.WaitGroup
		mu      sync.Mutex
		failed  []error
		reached []string
		slots   = make(chan struct{}, pushesAtOnce)
	)
	for _, r := range recipients {
		slots <- struct{}{} // freed in time, because every try ends with inTime
		sending.Go(func() {
			defer func() { <-slots }()
			ok, err := j.reach(inTime, n, r)
			mu.Lock()
			defer mu.Unlock()
			if ok {
				reached = append(reached, r.DeviceID)
			}
			if err != nil {
				failed = append(failed, err)
			}
		})
	}
	sending.Wait()
	if len(reached) > 0 {
		failed = append(failed, n.Pushed(ctx, j.Devices, reached))
	}
	return errors.Join(failed...)
}

// reach sends a notification to one device, and says whether anything there took it.
func (j *PushNotifications) reach(ctx context.Context, n notifications.Notification, r notifications.Recipient) (ok bool, err error) {
	var failed []error
	for _, to := range r.Targets {
		p := n.Push(r, to.Target)
		if p == nil {
			continue
		}
		switch err := j.send(ctx, to.Target, *p); {
		case err == nil:
			ok = true
		case errors.Is(err, devicepush.ErrGone):
			log.Printf("push_notifications: forgetting a token of the device %s: %v", r.DeviceID, err)
			failed = append(failed, j.Devices.ForgetToken(ctx, to))
		default:
			log.Printf("push_notifications: gave up on %s for the device %s: %v", n.Type(), r.DeviceID, err)
		}
	}
	return ok, errors.Join(failed...)
}

func (j *PushNotifications) send(ctx context.Context, to devicepush.Target, p devicepush.Push) error {
	err := j.Sender.Send(ctx, to, p)
	for _, pause := range pushPauses {
		if err == nil || errors.Is(err, devicepush.ErrGone) {
			break
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(pause):
		}
		err = j.Sender.Send(ctx, to, p)
	}
	return err
}
