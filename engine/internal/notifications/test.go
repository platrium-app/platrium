package notifications

import (
	"context"

	"platrium/internal/infra/push"
)

// TypeTest is the type of Test.
const TypeTest Type = "TEST"

// Test shows a message on one device, to see whether push notifications work there.
type Test struct {
	DeviceID string `json:"device_id"`
}

func (*Test) Type() Type { return TypeTest }

func (t *Test) Subject() (string, int64) { return t.DeviceID, 0 }

func (*Test) Live() bool { return false }

func (t *Test) Recipients(ctx context.Context, d *Devices) ([]Recipient, error) {
	return d.one(ctx, t.DeviceID)
}

func (*Test) Push(r Recipient, to push.Target) *push.Push {
	if to.Purpose == push.FileProvider {
		return &push.Push{Kind: push.Wake}
	}
	return &push.Push{
		Kind: push.Show, Title: "Test notification", Body: "Push notifications work on this device.",
		Data: map[string]string{"type": string(TypeTest), "device_id": r.DeviceID},
	}
}

func (*Test) Pushed(context.Context, *Devices, []string) error { return nil }
