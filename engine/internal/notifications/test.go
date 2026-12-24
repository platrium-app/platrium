package notifications

import (
	"context"

	"platrium/internal/infra/devicepush"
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

func (*Test) Push(r Recipient, to devicepush.Target) *devicepush.Push {
	if to.Purpose == devicepush.FileProvider {
		return &devicepush.Push{Kind: devicepush.Wake}
	}
	return &devicepush.Push{
		Kind: devicepush.Show, Title: "Test notification", Body: "Push notifications work on this device.",
		Data: map[string]string{"type": string(TypeTest), "device_id": r.DeviceID},
	}
}

func (*Test) Pushed(context.Context, *Devices, []string) error { return nil }
