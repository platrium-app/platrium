package fsops

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/filelock"
)

// Locks.
//
// A lock tells others that a file is being worked on, and keeps two editors from working on
// it apart. It doesn't stop anybody from saving: both saves become versions, and the one that
// was replaced without having been seen is marked. For that a lock knows the version that its
// holder's work is based on. A save that names the lock is based on that one, and moves it on.

// LockLifetime is how long a lock lasts unless it is renewed.
const LockLifetime = 30 * time.Minute

// lockKept is how long a lock stays after it ended. If its holder comes back by then, what
// others saved in the meantime still counts as not seen.
const lockKept = 24 * time.Hour

const maxLockIDLen = 1024

// FileLock is a lock that has not ended.
type FileLock struct {
	LockID string
	// UserID took it, with what Holder names. Holder may be empty.
	UserID, UserName, Holder string
	BaseVersionID            string
	EndsAt                   time.Time
}

// LockedError is an ErrConflict that says which lock is in the way.
type LockedError struct {
	// Lock is nil if the file has none.
	Lock *FileLock
}

func (e *LockedError) Error() string {
	if e.Lock == nil {
		return "the file is not locked"
	}
	return "the file has another lock"
}

func (*LockedError) Unwrap() error { return ErrConflict }

// LockRequest asks for a lock.
type LockRequest struct {
	FileID, LockID string
	// Replaces is the lock that the file must have now. With the same ID as LockID it renews
	// that one. If it is empty, the file must have no lock, or this one.
	Replaces string
	Holder   string
}

// TakeLock locks a file, or renews or replaces its lock. It fails with a LockedError if the
// file's lock isn't the expected one. Requires EDIT.
func (f *FSOps) TakeLock(ctx context.Context, p authz.Principal, req LockRequest) (*FileLock, error) {
	switch {
	case req.LockID == "" || len(req.LockID) > maxLockIDLen || strings.ContainsFunc(req.LockID, func(r rune) bool { return r < ' ' || r > '~' }):
		return nil, fmt.Errorf("%w: a lock ID has 1 to %d printable ASCII characters", ErrInvalid, maxLockIDLen)
	case !utf8.ValidString(req.Holder) || utf8.RuneCountInString(req.Holder) > maxNameLen:
		return nil, fmt.Errorf("%w: the holder's name can't be longer than %d characters", ErrInvalid, maxNameLen)
	}
	var lock *FileLock
	err := f.changeLock(ctx, p, req.FileID, func(tx *ent.Tx, file *ent.DriveItem, was *ent.FileLock) error {
		now := time.Now().UTC()
		expected := req.Replaces
		if expected == "" {
			expected = req.LockID
		}
		if held := was != nil && was.EndsAt.After(now); held && was.LockID != expected || !held && req.Replaces != "" {
			return &LockedError{Lock: lockFromEnt(was, now)}
		}
		ends := now.Add(LockLifetime).Truncate(time.Second)
		if was != nil && was.LockID == req.LockID {
			was.EndsAt = ends
			lock = lockFromEnt(was, now)
			return tx.FileLock.UpdateOneID(was.ID).SetEndsAt(ends).Exec(ctx)
		}
		if file.CurrentVersionID == nil {
			return fmt.Errorf("file %s has no content version", file.ID)
		}
		base := *file.CurrentVersionID
		if was != nil {
			if req.Replaces != "" {
				base = was.BaseVersionID // the same work under another ID
			}
			if err := tx.FileLock.DeleteOneID(was.ID).Exec(ctx); err != nil {
				return err
			}
		}
		// The same work under another ID is still the same lock to everybody else.
		if req.Replaces == "" || was.UserID != p.UserID {
			if err := audit.Items(ctx, tx, audit.FileLocked, lockDetails(req.Holder, was), file); err != nil {
				return err
			}
		}
		user, err := tx.User.Get(ctx, p.UserID)
		if err != nil {
			return err
		}
		made, err := tx.FileLock.Create().SetFileID(file.ID).SetLockID(req.LockID).SetUserID(user.ID).
			SetHolder(req.Holder).SetBaseVersionID(base).SetEndsAt(ends).Save(ctx)
		if err != nil {
			return err
		}
		made.Edges.User = user
		lock = lockFromEnt(made, now)
		return nil
	})
	return lock, err
}

// ReleaseLock takes a lock off a file. It fails with a LockedError if the file doesn't have
// this one. Whoever may edit the file can release it. Requires EDIT.
func (f *FSOps) ReleaseLock(ctx context.Context, p authz.Principal, fileID, lockID string) error {
	return f.changeLock(ctx, p, fileID, func(tx *ent.Tx, file *ent.DriveItem, was *ent.FileLock) error {
		if now := time.Now().UTC(); was == nil || was.LockID != lockID || !was.EndsAt.After(now) {
			return &LockedError{Lock: lockFromEnt(was, now)}
		}
		if err := audit.Items(ctx, tx, audit.FileUnlocked, lockDetails(was.Holder, was), file); err != nil {
			return err
		}
		return tx.FileLock.DeleteOneID(was.ID).Exec(ctx)
	})
}

// lockDetails says in an event what a lock is for, and whose lock it was before.
func lockDetails(holder string, was *ent.FileLock) audit.Details {
	details := audit.Details{"holder": holder}
	if was != nil && was.Edges.User != nil {
		details["locked_by.id"], details["locked_by.name"] = was.UserID, was.Edges.User.Email
	}
	return details
}

// GetLock returns a file's lock, or nil if it has none. Requires VIEW.
func (f *FSOps) GetLock(ctx context.Context, p authz.Principal, fileID string) (*FileLock, error) {
	if err := f.Require(ctx, p, fileID, authz.CapView); err != nil {
		return nil, err
	}
	row, err := f.db.FileLock.Query().Where(filelock.FileID(fileID)).WithUser().Only(ctx)
	if err != nil && !ent.IsNotFound(err) {
		return nil, fmt.Errorf("failed to read the file's lock: %w", err)
	}
	return lockFromEnt(row, time.Now().UTC()), nil
}

// DeleteEndedLocks removes the locks that nobody came back to.
func (f *FSOps) DeleteEndedLocks(ctx context.Context) (int, error) {
	n, err := f.db.FileLock.Delete().Where(filelock.EndsAtLTE(time.Now().UTC().Add(-lockKept))).Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("failed to delete the ended locks: %w", err)
	}
	return n, nil
}

// changeLock runs fn with a file and its lock, which may be nil or have ended. Requires EDIT.
// It holds the drive's lock, as every save does, so the lock's base can't be out of date.
func (f *FSOps) changeLock(ctx context.Context, p authz.Principal, fileID string, fn func(*ent.Tx, *ent.DriveItem, *ent.FileLock) error) error {
	if err := f.Require(ctx, p, fileID, authz.CapEdit); err != nil {
		return err
	}
	isFile := driveitem.And(driveitem.ID(fileID), driveitem.TenantID(p.TenantID), driveitem.KindEQ(driveitem.KindFILE))
	item, err := f.db.DriveItem.Query().Where(isFile).Only(ctx)
	if err == nil {
		err = f.db.LockDrive(ctx, item.DriveID, func(ctx context.Context, tx *ent.Tx) error {
			item, err := tx.DriveItem.Query().Where(isFile).Only(ctx)
			if err != nil {
				return err
			}
			was, err := tx.FileLock.Query().Where(filelock.FileID(fileID)).WithUser().Only(ctx)
			if err != nil && !ent.IsNotFound(err) {
				return fmt.Errorf("failed to read the file's lock: %w", err)
			}
			return fn(tx, item, was)
		})
	}
	if ent.IsNotFound(err) {
		return fmt.Errorf("%w: file not found", ErrNotFound)
	}
	return err
}

// savedWithTx returns the lock that a new version is saved with. A lock that ended while the content was on its way is good enough, unless
// somebody else has taken the file since.
func savedWithTx(ctx context.Context, tx *ent.Tx, fileID, lockID string) (*ent.FileLock, error) {
	row, err := tx.FileLock.Query().Where(filelock.FileID(fileID)).Only(ctx)
	if ent.IsNotFound(err) || err == nil && row.LockID != lockID {
		return nil, fmt.Errorf("%w: the file no longer has this lock", ErrConflict)
	}
	return row, err
}

// lockFromEnt returns nil for a lock that has ended.
func lockFromEnt(l *ent.FileLock, now time.Time) *FileLock {
	if l == nil || !l.EndsAt.After(now) {
		return nil
	}
	out := &FileLock{LockID: l.LockID, UserID: l.UserID, Holder: l.Holder, BaseVersionID: l.BaseVersionID, EndsAt: l.EndsAt.UTC()}
	if l.Edges.User != nil {
		out.UserName = l.Edges.User.DisplayName
	}
	return out
}
