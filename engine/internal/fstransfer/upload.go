package fstransfer

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/filelock"
)

// Bulk upload is planned, then committed.
//
// Planning (PlanUploads) is where the server makes every decision about a set
// of files and folders: whether the caller may write there and whether a file
// becomes a new file or a new version of an existing one. It does that for the
// whole set at once, in a handful of queries however many files there are, and
// returns one UploadClaims per file. The REST layer signs each into a ticket,
// so nothing has to be remembered.
//
// Names are not unique: items are addressed by ID, so two uploads with the same
// name simply sit side by side. Folders are created during planning; files are
// only planned, and nothing is visible until the bytes are up and CommitUploads
// runs.

// Limits on one call.
const (
	// MaxPlanEntries is how many entries one PlanUploads call accepts.
	MaxPlanEntries = 1000
	// MaxCommitEntries is how many files one CommitUploads call accepts.
	MaxCommitEntries = 1000
	// MaxFileSize is the largest file, 2 TiB: 524288 chunks of 4 MiB.
	MaxFileSize int64 = 2 << 40
)

// EntryKind is what a plan entry describes.
type EntryKind string

const (
	EntryFile   EntryKind = "file"
	EntryFolder EntryKind = "folder"
)

// UploadAction is what committing a planned file does.
type UploadAction string

const (
	// ActionCreate adds a new file.
	ActionCreate UploadAction = "create"
	// ActionNewVersion adds the next version to an existing file.
	ActionNewVersion UploadAction = "new_version"
)

// PlanEntry is one file or folder the caller wants uploaded.
type PlanEntry struct {
	// Ref names the entry within the request. Replies carry it back.
	Ref  string
	Kind EntryKind
	// ParentID is an existing folder. ParentRef names a folder entry that comes
	// earlier in the same request. Exactly one is set, except for an explicit new
	// version (FileID), which needs neither.
	ParentID  string
	ParentRef string
	Name      string
	Size      int64
	MimeType  string

	// FileID asks for a new version of that file regardless of names. It needs
	// BaseVersionID (the version the content was made from, checked at commit)
	// or Force, or LockID instead of the two (see fsops.TakeLock).
	FileID        string
	BaseVersionID string
	Force         bool
	LockID        string
	VersionName   string
}

// PlanParams is a PlanUploads request.
type PlanParams struct {
	Actor   authz.Principal
	Entries []PlanEntry
}

// UploadClaims is what planning decided about one file. The REST layer signs it
// into a ticket; CommitUploads trusts it only because of that signature.
type UploadClaims struct {
	Ref      string       `json:"r"`
	TenantID string       `json:"t"`
	UserID   string       `json:"u"`
	Action   UploadAction `json:"a"`
	FileID   string       `json:"f"`
	// VersionID is the version this upload creates. It is allocated up front and
	// is also what chunk receipts are bound to, so a retried commit is recognized.
	VersionID string `json:"v"`
	// ChunkOwner is whose chunks the version will have, also if the setting changes before
	// the commit.
	ChunkOwner string `json:"o"`
	// ParentID and Name are the destination of a created file.
	ParentID      string `json:"p,omitempty"`
	Name          string `json:"n,omitempty"`
	Size          int64  `json:"s"`
	MimeType      string `json:"m"`
	BaseVersionID string `json:"b,omitempty"`
	Force         bool   `json:"x,omitempty"`
	LockID        string `json:"k,omitempty"`
	VersionName   string `json:"l,omitempty"`
}

// PlannedEntry is the decision for one entry.
type PlannedEntry struct {
	Ref  string
	Kind EntryKind
	// Err is set when the entry cannot be uploaded, as one of the package's
	// sentinel errors wrapped with the reason. The rest of the plan is unaffected.
	Err error
	// ID is the folder created or, for a file, the file that will be created or
	// versioned.
	ID string
	// Name is the name the entry will have.
	Name string
	// Claims is set for a file that has bytes to upload.
	Claims *UploadClaims
}

// dest is a folder that entries are placed in during one plan.
type dest struct {
	id      string
	driveID string
	// level is how many folders created by this plan sit above it.
	level int
}

// PlanUploads decides what to do with every entry and creates the folders.
//
// The request as a whole is rejected (fsops.ErrInvalid) if it is empty, too large or
// repeats a ref. Anything wrong with one entry is reported on that entry and
// leaves the others alone.
func (f *Transfers) PlanUploads(ctx context.Context, params PlanParams) ([]*PlannedEntry, error) {
	if err := fsops.RequireActor(params.Actor); err != nil {
		return nil, err
	}
	if n := len(params.Entries); n == 0 || n > MaxPlanEntries {
		return nil, fmt.Errorf("%w: a plan takes 1 to %d entries, got %d", fsops.ErrInvalid, MaxPlanEntries, n)
	}
	refs := make(map[string]int, len(params.Entries))
	for i, e := range params.Entries {
		if e.Ref == "" {
			return nil, fmt.Errorf("%w: entry %d has no ref", fsops.ErrInvalid, i)
		}
		if _, dup := refs[e.Ref]; dup {
			return nil, fmt.Errorf("%w: ref %q is used twice", fsops.ErrInvalid, e.Ref)
		}
		refs[e.Ref] = i
	}

	p := params.Actor
	entries := slices.Clone(params.Entries)
	out := make([]*PlannedEntry, len(entries))
	var works []int // indices of entries that passed the checks below

	// Entry-level checks that need nothing from the database.
	for i, e := range entries {
		pe := &PlannedEntry{Ref: e.Ref, Kind: e.Kind}
		out[i] = pe
		switch {
		case e.Kind != EntryFile && e.Kind != EntryFolder:
			pe.Err = fmt.Errorf("%w: kind must be file or folder", fsops.ErrInvalid)
			continue
		case e.FileID != "" && e.Kind != EntryFile:
			pe.Err = fmt.Errorf("%w: only a file can be a new version", fsops.ErrInvalid)
			continue
		case e.Kind == EntryFile && (e.Size < 0 || e.Size > MaxFileSize):
			pe.Err = fmt.Errorf("%w: file size must be between 0 and %d bytes", fsops.ErrInvalid, MaxFileSize)
			continue
		case e.FileID != "" && e.BaseVersionID == "" && !e.Force && e.LockID == "":
			pe.Err = fmt.Errorf("%w: a new version needs base_version_id, force or lock_id", fsops.ErrInvalid)
			continue
		case e.LockID != "" && (e.FileID == "" || e.BaseVersionID != "" || e.Force):
			pe.Err = fmt.Errorf("%w: lock_id is for a new version, without base_version_id and force", fsops.ErrInvalid)
			continue
		case e.FileID == "" && (e.ParentID == "") == (e.ParentRef == ""):
			pe.Err = fmt.Errorf("%w: exactly one of parent_id and parent_ref is required", fsops.ErrInvalid)
			continue
		}
		if e.ParentRef != "" {
			if j, ok := refs[e.ParentRef]; !ok || j >= i || entries[j].Kind != EntryFolder {
				pe.Err = fmt.Errorf("%w: parent_ref must name a folder earlier in the request", fsops.ErrInvalid)
				continue
			}
		}
		if e.Kind == EntryFile && e.MimeType == "" {
			entries[i].MimeType = "application/octet-stream"
		}
		if e.FileID == "" {
			clean, err := fsops.CleanName(e.Name)
			if err != nil {
				pe.Err = err
				continue
			}
			entries[i].Name = clean
		}
		if _, err := fsops.CleanVersionName(e.VersionName); err != nil {
			pe.Err = err
			continue
		}
		works = append(works, i)
	}

	// One authorization pass over every existing folder and file named.
	var ids, parentIDs []string
	for _, i := range works {
		if e := entries[i]; e.ParentID != "" {
			ids = append(ids, e.ParentID)
			parentIDs = append(parentIDs, e.ParentID)
		} else if e.FileID != "" {
			ids = append(ids, e.FileID)
		}
	}
	caps := map[string]authz.Capability{}
	if len(ids) > 0 {
		var err error
		if caps, err = f.authz.CapsMany(ctx, p, ids); err != nil {
			return nil, err
		}
	}

	// The existing folders involved, and their drives.
	parentRows := map[string]*ent.DriveItem{}
	if len(parentIDs) > 0 {
		rows, err := f.db.DriveItem.Query().
			Where(driveitem.IDIn(slices.Compact(slices.Sorted(slices.Values(parentIDs)))...), driveitem.TenantID(p.TenantID), driveitem.KindEQ(driveitem.KindFOLDER)).
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			parentRows[r.ID] = r
		}
	}

	// Parents always come before their children in the request, so one pass in
	// order places every entry.
	type newFolder struct {
		id, parentID, driveID, name string
		level                       int
	}
	var created []newFolder
	maxLevel := 0
	planned := map[string]*dest{} // folders of this plan by ref
	var explicit []int            // new versions of named files
	driveOf := map[int]string{}   // the drive of each planned file, by index
	for _, i := range works {
		e, pe := entries[i], out[i]
		var d *dest
		switch {
		case e.FileID != "":
			if err := f.files.Deny(ctx, e.FileID, caps[e.FileID], authz.CapEdit, "file"); err != nil {
				pe.Err = err
				continue
			}
			explicit = append(explicit, i)
			continue
		case e.ParentID != "":
			if err := f.files.Deny(ctx, e.ParentID, caps[e.ParentID], authz.CapCreate, "destination folder"); err != nil {
				pe.Err = err
				continue
			}
			row := parentRows[e.ParentID]
			if row == nil {
				pe.Err = fmt.Errorf("%w: destination folder not found", fsops.ErrNotFound)
				continue
			}
			d = &dest{id: row.ID, driveID: row.DriveID}
		default:
			if d = planned[e.ParentRef]; d == nil { // its parent failed
				pe.Err = fmt.Errorf("%w: its parent folder could not be created", fsops.ErrNotFound)
				continue
			}
		}
		pe.ID, pe.Name = nanoid.Must(), e.Name
		if e.Kind == EntryFolder {
			level := 0
			if e.ParentRef != "" {
				level = d.level + 1
			}
			planned[e.Ref] = &dest{id: pe.ID, driveID: d.driveID, level: level}
			created = append(created, newFolder{pe.ID, d.id, d.driveID, e.Name, level})
			maxLevel = max(maxLevel, level)
			continue
		}
		driveOf[i] = d.driveID
		pe.Claims = &UploadClaims{Action: ActionCreate, FileID: pe.ID, VersionID: nanoid.Must(), ParentID: d.id, Name: e.Name}
	}
	sizes := map[int]int64{} // the current sizes of files that get a new version, by index
	if err := f.explicitFiles(ctx, p, entries, explicit, out, driveOf, sizes); err != nil {
		return nil, err
	}

	// What there is no room for fails now, before anything of it is sent.
	if len(driveOf) > 0 {
		st, err := f.files.Storage(ctx, f.db.Client, p.TenantID, slices.Collect(maps.Values(driveOf))...)
		if err != nil {
			return nil, err
		}
		for _, i := range slices.Sorted(maps.Keys(driveOf)) {
			if current, ok := sizes[i]; ok {
				err = st.AddVersion(driveOf[i], current, entries[i].Size)
			} else {
				err = st.AddFile(driveOf[i], entries[i].Size)
			}
			if err != nil {
				out[i].Err, out[i].Claims = err, nil
			}
		}
	}

	// Create the new folders: one bulk insert per level, all in one transaction.
	if len(created) > 0 {
		drives := make([]string, len(created))
		for i, nf := range created {
			drives[i] = nf.driveID
		}
		err := f.db.ChangeDrives(ctx, drives, func(ctx context.Context, tx *ent.Tx) error {
			for level := 0; level <= maxLevel; level++ {
				var builders []*ent.DriveItemCreate
				for _, nf := range created {
					if nf.level != level {
						continue
					}
					builders = append(builders, tx.DriveItem.Create().
						SetID(nf.id).SetTenantID(p.TenantID).SetDriveID(nf.driveID).SetParentID(nf.parentID).
						SetKind(driveitem.KindFOLDER).SetName(nf.name))
				}
				if len(builders) == 0 {
					continue
				}
				folders, err := tx.DriveItem.CreateBulk(builders...).Save(ctx)
				if err != nil {
					return err
				}
				if err := recordCreated(ctx, tx, audit.FolderCreated, folders); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	// Finish the claims.
	owner, err := f.files.ChunkOwner(ctx, p.TenantID)
	if err != nil {
		return nil, err
	}
	for _, i := range works {
		pe := out[i]
		if pe.Err != nil || pe.Claims == nil {
			continue
		}
		e, c := entries[i], pe.Claims
		c.Ref, c.TenantID, c.UserID, c.ChunkOwner = e.Ref, p.TenantID, p.UserID, owner
		c.Size, c.MimeType, c.VersionName = e.Size, e.MimeType, e.VersionName
		pe.ID = c.FileID
	}
	return out, nil
}

// explicitFiles resolves entries that name an existing file to version: it must
// exist, and the entry takes the file's current name. It adds their drives and sizes.
func (f *Transfers) explicitFiles(ctx context.Context, p authz.Principal, entries []PlanEntry, idx []int, out []*PlannedEntry, driveOf map[int]string, sizes map[int]int64) error {
	if len(idx) == 0 {
		return nil
	}
	ids := make([]string, len(idx))
	for k, i := range idx {
		ids[k] = entries[i].FileID
	}
	found, err := f.db.DriveItem.Query().
		Where(driveitem.IDIn(ids...), driveitem.TenantID(p.TenantID), driveitem.KindEQ(driveitem.KindFILE)).
		All(ctx)
	if err != nil {
		return err
	}
	rows := make(map[string]*ent.DriveItem, len(found))
	for _, r := range found {
		rows[r.ID] = r
	}
	locks, err := f.db.FileLock.Query().Where(filelock.FileIDIn(ids...), filelock.EndsAtGT(time.Now().UTC())).All(ctx)
	if err != nil {
		return err
	}
	lockOf := make(map[string]string, len(locks))
	for _, l := range locks {
		lockOf[l.FileID] = l.LockID
	}
	for _, i := range idx {
		e, pe := entries[i], out[i]
		row := rows[e.FileID]
		if row == nil {
			pe.Err = fmt.Errorf("%w: file not found", fsops.ErrNotFound)
			continue
		}
		if e.LockID != "" && e.LockID != lockOf[e.FileID] {
			pe.Err = fmt.Errorf("%w: the file doesn't have this lock", fsops.ErrConflict)
			continue
		}
		pe.Name = row.Name
		driveOf[i], sizes[i] = row.DriveID, 0
		if row.Size != nil {
			sizes[i] = *row.Size
		}
		pe.Claims = &UploadClaims{
			Action: ActionNewVersion, FileID: row.ID, VersionID: nanoid.Must(),
			BaseVersionID: e.BaseVersionID, Force: e.Force, LockID: e.LockID,
		}
	}
	return nil
}
