package notifications

import (
	"context"

	"platrium/internal/infra/devicepush"
)

// TypeDriveChanged is the type of DriveChanged.
const TypeDriveChanged Type = "DRIVE_CHANGED"

// DriveChanged says that something in a drive changed, but not what. The change feed
// knows that, and checks who may see it.
type DriveChanged struct {
	DriveID string `json:"drive_id"`
	// Generation is what the change raised the drive's generation to.
	Generation int64 `json:"generation"`
}

func (*DriveChanged) Type() Type { return TypeDriveChanged }

func (d *DriveChanged) Subject() (string, int64) { return d.DriveID, d.Generation }

func (*DriveChanged) Live() bool { return true }

// Recipients are the devices that read the feed of the drive, and not this far.
func (d *DriveChanged) Recipients(ctx context.Context, devices *Devices) ([]Recipient, error) {
	return devices.behind(ctx, d.DriveID, d.Generation)
}

func (d *DriveChanged) Push(r Recipient, to devicepush.Target) *devicepush.Push {
	if to.Transport == devicepush.APNS && to.Purpose == devicepush.App {
		return nil // Finder and Files are woken instead. The app itself looks when it opens.
	}
	return &devicepush.Push{
		Kind: devicepush.Wake, Replaces: d.DriveID,
		Data: map[string]string{"type": string(TypeDriveChanged), "device_id": r.DeviceID},
	}
}

func (d *DriveChanged) Pushed(ctx context.Context, devices *Devices, deviceIDs []string) error {
	return devices.told(ctx, d.DriveID, d.Generation, deviceIDs)
}
