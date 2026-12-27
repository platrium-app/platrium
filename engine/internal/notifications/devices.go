package notifications

import (
	"context"
	"fmt"
	"slices"
	"time"

	"platrium/internal/audit"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/device"
	"platrium/internal/infra/db/ent/devicepushtarget"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/drivefollower"
	"platrium/internal/infra/devicepush"
)

const (
	// pushAgain is after how long a device that was pushed, and didn't read the feed
	// since, is pushed once more. The push may have got lost.
	pushAgain = 5 * time.Minute
	idBatch   = 500
)

// Devices knows what can be pushed to, and which devices keep up with which drives.
//
// Nobody works out who can see a change. Reading the feed of a drive makes a device a
// follower of it, and the feed itself checks what it may read. So a device that lost
// access gets a last push, finds out, and is forgotten.
type Devices struct {
	db  *db.DB
	now func() time.Time
	// again asks for a push of what a device missed.
	again func(Pushable)
}

// NewDevices returns the devices in a database. again is the broker's Push, and may be
// nil where no feed is read.
func NewDevices(d *db.DB, again func(Pushable)) *Devices {
	return &Devices{db: d, now: time.Now, again: again}
}

// Recipient is a device that a push has to reach, with all that can be reached on it.
type Recipient struct {
	DeviceID string
	Targets  []Target
}

// Target is a devicepush.Target with the row it is from.
type Target struct {
	devicepush.Target
	ID string
}

// Follows says which drives a device can read the feed of, with the generation each is
// at. For a drive that is new to it, the device starts from there. All others that it
// followed are forgotten.
func (d *Devices) Follows(ctx context.Context, deviceID string, drives map[string]int64) error {
	rows, err := d.db.DriveFollower.Query().Where(drivefollower.DeviceID(deviceID)).All(ctx)
	if err != nil {
		return fmt.Errorf("failed to read what a device follows: %w", err)
	}
	known := map[string]bool{}
	var gone []string
	for _, r := range rows {
		known[r.DriveID] = true
		if _, still := drives[r.DriveID]; !still {
			gone = append(gone, r.ID)
		}
	}
	for ids := range slices.Chunk(gone, idBatch) {
		if _, err := d.db.DriveFollower.Delete().Where(drivefollower.IDIn(ids...)).Exec(ctx); err != nil {
			return fmt.Errorf("failed to forget what a device follows: %w", err)
		}
	}
	for id, generation := range drives {
		if known[id] {
			continue
		}
		if err := d.follow(ctx, deviceID, id, generation); err != nil {
			return err
		}
	}
	return nil
}

// Read says that a device read the feed of a drive up to a generation.
func (d *Devices) Read(ctx context.Context, deviceID, driveID string, generation int64) error {
	row, err := d.db.DriveFollower.Query().
		Where(drivefollower.DeviceID(deviceID), drivefollower.DriveID(driveID)).Only(ctx)
	if ent.IsNotFound(err) {
		return d.follow(ctx, deviceID, driveID, generation)
	}
	if err != nil {
		return fmt.Errorf("failed to read what a device follows: %w", err)
	}
	if row.Seen >= generation {
		return nil // Usually nothing changed, and then nothing is written.
	}
	err = d.db.DriveFollower.Update().
		Where(drivefollower.ID(row.ID), drivefollower.SeenLT(generation)).SetSeen(generation).Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to save how far a device read: %w", err)
	}
	if d.again == nil {
		return nil
	}
	// Until now a device that had been told got no more pushes. If the drive changed while
	// it was reading, nobody told it.
	now, err := d.db.Drive.Query().Where(drive.ID(driveID)).Select(drive.FieldGeneration).Only(ctx)
	if ent.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to load a drive: %w", err)
	}
	if now.Generation > generation {
		d.again(&DriveChanged{DriveID: driveID, Generation: now.Generation})
	}
	return nil
}

func (d *Devices) follow(ctx context.Context, deviceID, driveID string, seen int64) error {
	err := d.db.DriveFollower.Create().SetDeviceID(deviceID).SetDriveID(driveID).SetSeen(seen).Exec(ctx)
	// Two requests of one device can both be the first, and the device or the drive can be
	// deleted meanwhile.
	if err != nil && !ent.IsConstraintError(err) {
		return fmt.Errorf("failed to save what a device follows: %w", err)
	}
	return nil
}

// behind lists the devices that follow a drive, didn't read it up to a generation, and
// weren't told already.
func (d *Devices) behind(ctx context.Context, driveID string, generation int64) ([]Recipient, error) {
	rows, err := d.db.DriveFollower.Query().
		Where(
			drivefollower.DriveID(driveID), drivefollower.SeenLT(generation),
			drivefollower.HasDeviceWith(device.HasDevicepushTargets()),
		).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list the followers of a drive: %w", err)
	}
	var ids []string
	for _, r := range rows {
		if r.Pushed > r.Seen && r.PushedAt != nil && d.now().Sub(*r.PushedAt) < pushAgain {
			continue
		}
		ids = append(ids, r.DeviceID)
	}
	return d.recipients(ctx, ids)
}

// told saves that devices were pushed about a drive.
func (d *Devices) told(ctx context.Context, driveID string, generation int64, deviceIDs []string) error {
	for ids := range slices.Chunk(deviceIDs, idBatch) {
		err := d.db.DriveFollower.Update().
			Where(drivefollower.DriveID(driveID), drivefollower.DeviceIDIn(ids...)).
			SetPushed(generation).SetPushedAt(d.now().UTC()).Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to save who was pushed: %w", err)
		}
	}
	return nil
}

func (d *Devices) one(ctx context.Context, deviceID string) ([]Recipient, error) {
	return d.recipients(ctx, []string{deviceID})
}

// recipients returns the devices among these that can be reached.
func (d *Devices) recipients(ctx context.Context, deviceIDs []string) ([]Recipient, error) {
	var out []Recipient
	for ids := range slices.Chunk(deviceIDs, idBatch) {
		rows, err := d.db.DevicepushTarget.Query().Where(devicepushtarget.DeviceIDIn(ids...)).
			Order(devicepushtarget.ByDeviceID(), devicepushtarget.ByPurpose()).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list push targets: %w", err)
		}
		for _, r := range rows {
			if len(out) == 0 || out[len(out)-1].DeviceID != r.DeviceID {
				out = append(out, Recipient{DeviceID: r.DeviceID})
			}
			last := &out[len(out)-1]
			last.Targets = append(last.Targets, Target{ID: r.ID, Target: devicepush.Target{
				Transport: devicepush.Transport(r.Transport), Purpose: devicepush.Purpose(r.Purpose), Token: r.Token, Domain: r.Domain,
			}})
		}
	}
	return out, nil
}

// SetTarget saves what reaches a device for one purpose, instead of what did before.
// Somebody who signs in again on the same phone gets a new device there. The old one
// loses the token, so that nothing arrives twice.
func (d *Devices) SetTarget(ctx context.Context, deviceID string, t devicepush.Target) error {
	return d.db.WithTx(ctx, func(tx *ent.Tx) error {
		// Apps say it again whenever they start.
		same, err := tx.DevicepushTarget.Query().Where(
			devicepushtarget.DeviceID(deviceID), devicepushtarget.Purpose(string(t.Purpose)), devicepushtarget.Token(t.Token),
		).Exist(ctx)
		if err != nil {
			return fmt.Errorf("failed to look for a push target: %w", err)
		}
		if !same {
			audit.InTx(ctx, tx, audit.Event{
				Action: audit.PushChanged, Item: audit.Party{Type: "device", ID: deviceID},
				Details: audit.Details{"push": "on", "transport": string(t.Transport), "purpose": string(t.Purpose)},
			})
		}
		owner, err := tx.Device.Query().Where(device.ID(deviceID)).Select(device.FieldUserID).String(ctx)
		if err != nil {
			return fmt.Errorf("failed to load a device: %w", err)
		}
		_, err = tx.DevicepushTarget.Delete().Where(
			devicepushtarget.DeviceIDNEQ(deviceID), devicepushtarget.Purpose(string(t.Purpose)), devicepushtarget.Token(t.Token),
			devicepushtarget.HasDeviceWith(device.UserID(owner)),
		).Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to clear old push targets: %w", err)
		}
		n, err := tx.DevicepushTarget.Update().
			Where(devicepushtarget.DeviceID(deviceID), devicepushtarget.Purpose(string(t.Purpose))).
			SetTransport(string(t.Transport)).SetToken(t.Token).SetDomain(t.Domain).Save(ctx)
		if err != nil {
			return fmt.Errorf("failed to save a push target: %w", err)
		}
		if n > 0 {
			return nil
		}
		err = tx.DevicepushTarget.Create().SetDeviceID(deviceID).SetPurpose(string(t.Purpose)).
			SetTransport(string(t.Transport)).SetToken(t.Token).SetDomain(t.Domain).Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to save a push target: %w", err)
		}
		return nil
	})
}

// ClearTargets ends all pushes to a device.
func (d *Devices) ClearTargets(ctx context.Context, deviceID string) error {
	return d.db.WithTx(ctx, func(tx *ent.Tx) error {
		n, err := tx.DevicepushTarget.Delete().Where(devicepushtarget.DeviceID(deviceID)).Exec(ctx)
		if err != nil {
			return fmt.Errorf("failed to clear push targets: %w", err)
		}
		if n > 0 {
			audit.InTx(ctx, tx, audit.Event{
				Action: audit.PushChanged, Item: audit.Party{Type: "device", ID: deviceID}, Details: audit.Details{"push": "off"},
			})
		}
		return nil
	})
}

// ForgetToken removes a target whose token no longer works, unless it has another by now.
func (d *Devices) ForgetToken(ctx context.Context, t Target) error {
	_, err := d.db.DevicepushTarget.Delete().Where(devicepushtarget.ID(t.ID), devicepushtarget.Token(t.Token)).Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to forget a push token: %w", err)
	}
	return nil
}

// Reachable returns which of these devices have a push target.
func (d *Devices) Reachable(ctx context.Context, deviceIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	for ids := range slices.Chunk(deviceIDs, idBatch) {
		found, err := d.db.DevicepushTarget.Query().Where(devicepushtarget.DeviceIDIn(ids...)).Select(devicepushtarget.FieldDeviceID).Strings(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list push targets: %w", err)
		}
		for _, id := range found {
			out[id] = true
		}
	}
	return out, nil
}
