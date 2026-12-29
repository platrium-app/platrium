package fstransfer

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/fileversion"
)

// UploadCommit is one planned file whose bytes are up.
type UploadCommit struct {
	// Claims come from a ticket the caller has already verified.
	Claims UploadClaims
	// HexHashes are the file's chunks in order, each already checked against its receipt.
	HexHashes []string
}

// CommitResult is what committing one file did.
type CommitResult struct {
	Ref       string
	FileID    string
	VersionID string
	// ParentID is the folder whose listing changed.
	ParentID string
	// Replayed marks a commit that had already happened: the ticket's version
	// existed, so nothing was written and the original result is returned. The same
	// goes for content that the file has already: VersionID is then the current one.
	Replayed bool
	// Err is set when this file could not be committed. The others are unaffected.
	Err error
}

// CommitUploads makes planned files real. The actor is the user the tickets
// were issued to, resolved afresh, so access removed since planning is honored.
//
// Whatever the number of files, authorization is one pass over the distinct
// folders and files involved, and new files are inserted in two statements. A
// file whose ticket was already committed returns its original result, so a
// commit whose reply was lost can be sent again.
//
// The call fails as a whole only for a malformed request. A failure that is one
// file's own (a file changed since its base version) is reported on that file.
func (f *Transfers) CommitUploads(ctx context.Context, actor authz.Principal, commits []UploadCommit) ([]*CommitResult, error) {
	if err := fsops.RequireActor(actor); err != nil {
		return nil, err
	}
	if n := len(commits); n == 0 || n > MaxCommitEntries {
		return nil, fmt.Errorf("%w: a commit takes 1 to %d files, got %d", fsops.ErrInvalid, MaxCommitEntries, n)
	}

	out := make([]*CommitResult, len(commits))
	seen := map[string]bool{}
	var live []int // indices still being committed
	for i, c := range commits {
		cl := c.Claims
		out[i] = &CommitResult{Ref: cl.Ref, FileID: cl.FileID, VersionID: cl.VersionID, ParentID: cl.ParentID}
		switch {
		case cl.TenantID != actor.TenantID || cl.UserID != actor.UserID:
			out[i].Err = fmt.Errorf("%w: this ticket was issued to someone else", fsops.ErrForbidden)
			f.files.Refused(ctx, cmp.Or(cl.ParentID, cl.FileID), out[i].Err)
		case cl.Action != ActionCreate && cl.Action != ActionNewVersion:
			out[i].Err = fmt.Errorf("%w: unknown action %q", fsops.ErrInvalid, cl.Action)
		case seen[cl.VersionID]:
			out[i].Err = fmt.Errorf("%w: the same ticket was sent twice in one commit", fsops.ErrInvalid)
		default:
			seen[cl.VersionID] = true
			if err := fsops.CheckGeometry(cl.Size, len(c.HexHashes)); err != nil {
				out[i].Err = err
				continue
			}
			live = append(live, i)
		}
	}

	// One authorization pass: CREATE on each folder that gets a file, EDIT on
	// each file that gets a version.
	var ids []string
	for _, i := range live {
		cl := commits[i].Claims
		if cl.Action == ActionCreate {
			ids = append(ids, cl.ParentID)
		} else {
			ids = append(ids, cl.FileID)
		}
	}
	caps := map[string]authz.Capability{}
	if len(ids) > 0 {
		var err error
		if caps, err = f.authz.CapsMany(ctx, actor, ids); err != nil {
			return nil, err
		}
	}
	live = slices.DeleteFunc(live, func(i int) bool {
		cl := commits[i].Claims
		var err error
		if cl.Action == ActionCreate {
			err = f.files.Deny(ctx, cl.ParentID, caps[cl.ParentID], authz.CapCreate, "destination folder")
		} else {
			err = f.files.Deny(ctx, cl.FileID, caps[cl.FileID], authz.CapEdit, "file")
		}
		out[i].Err = err
		return err != nil
	})

	// A ticket whose version already exists was committed before.
	if len(live) > 0 {
		vids := make([]string, len(live))
		for k, i := range live {
			vids[k] = commits[i].Claims.VersionID
		}
		existing, err := f.db.FileVersion.Query().
			Where(fileversion.IDIn(vids...), fileversion.TenantID(actor.TenantID)).
			All(ctx)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]*ent.FileVersion, len(existing))
		for _, v := range existing {
			byID[v.ID] = v
		}
		live = slices.DeleteFunc(live, func(i int) bool {
			cl := commits[i].Claims
			v := byID[cl.VersionID]
			if v == nil {
				return false
			}
			if v.FileID != cl.FileID {
				out[i].Err = fmt.Errorf("%w: this ticket's version belongs to another file", fsops.ErrConflict)
			} else {
				out[i].Replayed = true
			}
			return true
		})
	}

	// The drive each file is in or goes into.
	target := func(i int) string {
		if cl := commits[i].Claims; cl.Action == ActionNewVersion {
			return cl.FileID
		}
		return commits[i].Claims.ParentID
	}
	rowOf := map[string]*ent.DriveItem{}
	driveOf := map[string]string{}
	if len(live) > 0 {
		targets := make([]string, len(live))
		for k, i := range live {
			targets[k] = target(i)
		}
		rows, err := f.db.DriveItem.Query().
			Where(driveitem.IDIn(slices.Compact(slices.Sorted(slices.Values(targets)))...), driveitem.TenantID(actor.TenantID)).
			Select(driveitem.FieldID, driveitem.FieldDriveID, driveitem.FieldKind, driveitem.FieldSize, driveitem.FieldCurrentVersionID).
			All(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			driveOf[r.ID], rowOf[r.ID] = r.DriveID, r
		}
	}
	live = slices.DeleteFunc(live, func(i int) bool {
		row := rowOf[target(i)]
		switch isCreate := commits[i].Claims.Action == ActionCreate; {
		case isCreate && (row == nil || row.Kind != driveitem.KindFOLDER):
			out[i].Err = fmt.Errorf("%w: destination folder not found", fsops.ErrNotFound)
		case !isCreate && (row == nil || row.Kind != driveitem.KindFILE):
			out[i].Err = fmt.Errorf("%w: file not found", fsops.ErrNotFound)
		}
		return out[i].Err != nil
	})

	// Saving what a file holds already adds nothing. A device repeats a save if it
	// crashed before it heard that the first one worked.
	var sameErr error
	live = slices.DeleteFunc(live, func(i int) bool {
		cl := commits[i].Claims
		if cl.Action != ActionNewVersion || cl.VersionName != "" || sameErr != nil {
			return false
		}
		row := rowOf[cl.FileID]
		if row.CurrentVersionID == nil || row.Size == nil || *row.Size != cl.Size {
			return false
		}
		same, err := f.holds(ctx, *row.CurrentVersionID, commits[i].HexHashes)
		if sameErr = err; !same {
			return false
		}
		out[i].VersionID, out[i].Replayed = *row.CurrentVersionID, true
		return true
	})
	if sameErr != nil {
		return nil, sameErr
	}

	// Manifests are written before any row refers to them. One left by a commit
	// that then fails is never deleted here: the client may send the commit again,
	// and that writes the same pages.
	manifests := make(map[int]fsops.Content, len(live))
	live = slices.DeleteFunc(live, func(i int) bool {
		c := commits[i]
		name, err := fsops.CleanVersionName(c.Claims.VersionName)
		if err == nil {
			var ref fsops.ManifestRef
			if ref, err = f.manifests.Put(ctx, c.Claims.VersionID, c.Claims.ChunkOwner, c.HexHashes); err == nil {
				manifests[i] = fsops.Content{Size: c.Claims.Size, MimeType: c.Claims.MimeType, Ref: ref, Name: name}
			}
		}
		out[i].Err = err
		return err != nil
	})
	if len(live) == 0 {
		return out, nil
	}
	chunks := make([][]fsops.ChunkID, len(live))
	for k, i := range live {
		chunks[k] = fsops.ChunkIDs(commits[i].Claims.ChunkOwner, commits[i].HexHashes)
	}
	waitsFor, err := f.files.WaitsFor(ctx, chunks)
	if err != nil {
		return nil, fmt.Errorf("failed to look which chunks arrived: %w", err)
	}
	for k, i := range live {
		c := manifests[i]
		c.WaitsFor = waitsFor[k]
		manifests[i] = c
	}

	drives := make([]string, len(live))
	for k, i := range live {
		drives[k] = driveOf[target(i)]
	}
	if err := f.db.ChangeDrives(ctx, drives, func(ctx context.Context, tx *ent.Tx) error {
		return f.commitLive(ctx, tx, actor, commits, live, manifests, driveOf, out)
	}); err != nil {
		return nil, err
	}
	for _, i := range live {
		if out[i].Err == nil && commits[i].Claims.Action == ActionNewVersion {
			f.files.NoteVersion(ctx, actor.UserID, out[i].FileID)
		}
	}
	f.files.CheckArrived(ctx, waitsFor...)
	saved := make(map[string]fsops.Content, len(live))
	for _, i := range live {
		if out[i].Err == nil && !out[i].Replayed {
			saved[out[i].VersionID] = manifests[i]
		}
	}
	f.files.WantThumbnails(ctx, saved)
	return out, nil
}

// holds reports whether a version has these bytes, whoever owns its chunks.
func (f *Transfers) holds(ctx context.Context, versionID string, hexHashes []string) (bool, error) {
	v, err := f.db.FileVersion.Get(ctx, versionID)
	if ent.IsNotFound(err) {
		return false, nil // no longer current
	}
	if err != nil {
		return false, err
	}
	ref, err := fsops.ParseManifestRef(v.Manifest)
	if err != nil || ref.Chunks() != len(hexHashes) {
		return false, err
	}
	const step = 16 * 1024
	for first := 0; first < len(hexHashes); first += step {
		have, err := f.manifests.Chunks(ctx, ref, first, step)
		if err != nil {
			return false, err
		}
		if !slices.EqualFunc(have, hexHashes[first:first+len(have)], func(c fsops.ChunkID, hash string) bool { return c.Hash == hash }) {
			return false, nil
		}
	}
	return true, nil
}

// commitLive writes the given commits inside tx: new files in one bulk insert,
// new versions one compare-and-swap each.
func (f *Transfers) commitLive(ctx context.Context, tx *ent.Tx, actor authz.Principal, commits []UploadCommit, live []int, manifests map[int]fsops.Content, driveOf map[string]string, out []*CommitResult) error {
	st, err := f.files.Storage(ctx, tx.Client(), actor.TenantID, slices.Collect(maps.Values(driveOf))...)
	if err != nil {
		return err
	}
	var creates []fsops.NewFile
	for _, i := range live {
		cl := commits[i].Claims
		out[i].Err = nil // the transaction may be tried again
		if cl.Action == ActionCreate {
			if out[i].Err = st.AddFile(driveOf[cl.ParentID], cl.Size); out[i].Err != nil {
				continue
			}
			creates = append(creates, fsops.NewFile{
				FileID: cl.FileID, VersionID: cl.VersionID, DriveID: driveOf[cl.ParentID], ParentID: cl.ParentID,
				Name: cl.Name, C: manifests[i],
			})
		}
	}
	if len(creates) > 0 {
		files, err := fsops.CreateFilesTx(ctx, tx, actor.TenantID, actor.UserID, creates)
		if err != nil {
			return err
		}
		if err := recordCreated(ctx, tx, audit.FileCreated, files); err != nil {
			return err
		}
	}

	written := len(creates)
	for _, i := range live {
		cl := commits[i].Claims
		if cl.Action != ActionNewVersion {
			continue
		}
		_, item, err := fsops.AppendVersionTx(db.InDrive(ctx, driveOf[cl.FileID]), tx, st, actor.TenantID, actor.UserID, fsops.NewVersion{
			FileID: cl.FileID, VersionID: cl.VersionID, Base: cl.BaseVersionID, Force: cl.Force, LockID: cl.LockID, C: manifests[i],
		})
		if err != nil {
			// These are this file's own outcome, not the batch's.
			if errors.Is(err, fsops.ErrConflict) || errors.Is(err, fsops.ErrNotFound) || errors.Is(err, fsops.ErrStorageFull) {
				out[i].Err = err
				continue
			}
			return err
		}
		if err := audit.Items(ctx, tx, audit.FileSaved, audit.Details{"version.id": cl.VersionID}, item); err != nil {
			return err
		}
		out[i].ParentID = *item.ParentID
		written++
	}
	if written == 0 {
		return db.ErrNothingChanged
	}
	return st.Save(ctx, tx)
}

// recordCreated tells the audit log about new files or folders.
func recordCreated(ctx context.Context, tx *ent.Tx, action audit.Action, items []*ent.DriveItem) error {
	byDrive := map[string][]*ent.DriveItem{}
	for _, i := range items {
		byDrive[i.DriveID] = append(byDrive[i.DriveID], i)
	}
	for _, items := range byDrive {
		if err := audit.Items(ctx, tx, action, nil, items...); err != nil {
			return err
		}
	}
	return nil
}
