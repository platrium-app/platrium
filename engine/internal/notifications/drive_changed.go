package notifications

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
