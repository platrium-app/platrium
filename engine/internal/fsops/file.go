package fsops

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"entgo.io/ent/dialect/sql"
	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/fileversion"
)

// maxVersionNameLen bounds a version label, in characters.
const maxVersionNameLen = 255

// FSOps encapsulates the domain logic for Platrium file system operations.
type FSOps struct {
	db        *db.DB
	manifests *ManifestStore
	authz     Access

	// ChunkStore says which chunks storage has confirmed. Without it, all count as
	// confirmed.
	ChunkStore *ChunkStore

	// TrashRetention is how long an item stays in the trash before it is
	// deleted for good.
	TrashRetention time.Duration
	// FeedRetention is how long the change feed remembers what was deleted for good.
	FeedRetention time.Duration
	// TenantLimit reads the limit of a whole tenant, if this edition has them.
	TenantLimit TenantLimit
	// DeletedForever is called after items were deleted for good, if it is set. Their
	// storage is free once PurgeTrash has run.
	DeletedForever func(ctx context.Context)
	// VersionAdded is called after a file got a new version, if it is set.
	VersionAdded func(ctx context.Context, fileID string)
	// ThumbnailsWanted is called with versions that can get a thumbnail now, if it is set.
	ThumbnailsWanted func(ctx context.Context, versionIDs []string)
	// FeedEpoch is part of every token of the change feed (see cluster.Cluster).
	FeedEpoch string
}

// Access is what the file system asks the authorization engine.
type Access interface {
	authz.Resolver
	authz.Checker
	// SharedWithMe is as in authz.Sharing.
	SharedWithMe(ctx context.Context, p authz.Principal, limit int, after string) ([]authz.SharedItem, error)
}

// File is a file in a drive's tree as of one version: its current one unless
// a specific version was asked for. Size, MimeType and Manifest describe that
// version's content.
type File struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id"`
	ParentID  string    `json:"parent_id"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	MimeType  string    `json:"mime_type"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	// VersionID is the version described.
	VersionID string `json:"version_id"`
	// Manifest lists the chunks of that version. Read it through ManifestStore.
	Manifest ManifestRef `json:"-"`
	// Processing says that storage hasn't confirmed all of its chunks yet, so it can't be
	// downloaded in full.
	Processing bool `json:"processing"`
	// Thumbnail is the chunk that is that version's thumbnail, or empty.
	Thumbnail ChunkID `json:"-"`
	// Caps is what the calling principal may do with the file.
	Caps authz.Capability `json:"-"`
	// Labels is only set for a copy that was just made.
	Labels Labels `json:"-"`
}

// FileVersion is one immutable upload of a file.
type FileVersion struct {
	ID     string `json:"id"`
	FileID string `json:"file_id"`
	// Name is the label the user gave the version, empty when it has none.
	Name      string      `json:"name,omitempty"`
	Size      int64       `json:"size"`
	MimeType  string      `json:"mime_type"`
	Manifest  ManifestRef `json:"-"`
	CreatedBy string      `json:"created_by,omitempty"`
	CreatedAt time.Time   `json:"created_at"`
	// IsCurrent is true for the version the file shows today.
	IsCurrent bool `json:"is_current"`
	// ReplacedUnseen is true if it was replaced by a save that wasn't based on it.
	ReplacedUnseen bool `json:"replaced_unseen,omitempty"`
}

func NewFSOps(d *db.DB, m *ManifestStore, az Access) *FSOps {
	return &FSOps{db: d, manifests: m, authz: az, TrashRetention: DefaultTrashRetention, FeedRetention: DefaultFeedRetention}
}

// ChunkLen is how many bytes a chunk of a file of this size has. Only the last one can be
// shorter than ChunkSize. An empty file has none.
func ChunkLen(size int64, last bool) int64 {
	if !last {
		return ChunkSize
	}
	return (size-1)%ChunkSize + 1
}

// CheckGeometry rejects content whose chunk count cannot belong to its size.
// Every chunk but the last is exactly ChunkSize, so the count is determined.
func CheckGeometry(size int64, chunks int) error {
	if size < 0 {
		return fmt.Errorf("%w: negative file size", ErrInvalid)
	}
	want := (size + ChunkSize - 1) / ChunkSize
	if int64(chunks) != want {
		return fmt.Errorf("%w: %d chunks cannot hold %d bytes (expected %d)", ErrInvalid, chunks, size, want)
	}
	return nil
}

// CleanVersionName trims a label and treats blank as no label.
func CleanVersionName(name string) (*string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, nil
	}
	if utf8.RuneCountInString(name) > maxVersionNameLen {
		return nil, fmt.Errorf("%w: version name is longer than %d characters", ErrInvalid, maxVersionNameLen)
	}
	return &name, nil
}

// Content is what a new version holds.
type Content struct {
	Size     int64
	MimeType string
	Ref      ManifestRef
	Name     *string
	// WaitsFor is the last chunk that storage hasn't confirmed, or nil. A copy has that of
	// its source. Call CheckArrived once it is saved.
	WaitsFor *Awaited
	// Thumbnail is the hash of its thumbnail, if there is one already. Otherwise, call
	// WantThumbnails once it is saved.
	Thumbnail string
}

// versionCreate prepares the insert of a version row.
func versionCreate(tx *ent.Tx, tenantID, fileID, versionID string, c Content, createdBy string) *ent.FileVersionCreate {
	create := tx.FileVersion.Create().
		SetID(versionID).
		SetTenantID(tenantID).
		SetFileID(fileID).
		SetNillableName(c.Name).
		SetSize(c.Size).
		SetMimeType(c.MimeType).
		SetChunkCount(c.Ref.Chunks()).
		SetManifest(c.Ref.Bytes())
	if c.WaitsFor != nil {
		create.SetWaitsFor(c.WaitsFor.Chunk.Hash).SetWaitsForIndex(c.WaitsFor.Index)
	}
	if c.Thumbnail != "" || !canHaveThumbnail(c.MimeType, c.Size) {
		create.SetThumbnail(c.Thumbnail)
	}
	if id := c.Ref.StoreID(); id != "" {
		create.SetManifestID(id)
	}
	if createdBy != "" {
		create.SetCreatedBy(createdBy)
	}
	return create
}

// NewFile is one file to insert, with its first version.
type NewFile struct {
	FileID, VersionID, DriveID, ParentID, Name string
	C                                          Content
}

// CreateFilesTx inserts files and their first versions, however many, in two
// statements. The caller has made room for them with Storage.AddFile.
func CreateFilesTx(ctx context.Context, tx *ent.Tx, tenantID, createdBy string, files []NewFile) ([]*ent.DriveItem, error) {
	items := make([]*ent.DriveItemCreate, len(files))
	versions := make([]*ent.FileVersionCreate, len(files))
	for i, nf := range files {
		items[i] = tx.DriveItem.Create().
			SetID(nf.FileID).
			SetTenantID(tenantID).
			SetDriveID(nf.DriveID).
			SetParentID(nf.ParentID).
			SetKind(driveitem.KindFILE).
			SetName(nf.Name).
			SetSize(nf.C.Size).
			SetMimeType(nf.C.MimeType).
			SetCurrentVersionID(nf.VersionID).
			SetProcessing(nf.C.WaitsFor != nil).
			SetHasThumbnail(nf.C.Thumbnail != "")
		versions[i] = versionCreate(tx, tenantID, nf.FileID, nf.VersionID, nf.C, createdBy)
	}
	created, err := tx.DriveItem.CreateBulk(items...).Save(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create files: %w", err)
	}
	if err := tx.FileVersion.CreateBulk(versions...).Exec(ctx); err != nil {
		return nil, fmt.Errorf("failed to create file versions: %w", err)
	}
	return created, nil
}

// appendVersion adds a version to a file and makes it current.
func (f *FSOps) appendVersion(ctx context.Context, actor authz.Principal, fileID string, c Content, details audit.Details) (*FileVersion, error) {
	var created *ent.FileVersion
	err := f.changeItem(ctx, actor.TenantID, fileID, func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem) error {
		st, err := f.Storage(ctx, tx.Client(), actor.TenantID, item.DriveID)
		if err != nil {
			return err
		}
		if created, _, err = AppendVersionTx(ctx, tx, st, actor.TenantID, actor.UserID, NewVersion{FileID: fileID, VersionID: nanoid.Must(), Force: true, C: c}); err != nil {
			return err
		}
		details["version.id"] = created.ID
		if err := audit.Items(ctx, tx, audit.VersionRestored, details, item); err != nil {
			return err
		}
		return st.Save(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	f.NoteVersion(ctx, actor.UserID, fileID)
	f.CheckArrived(ctx, c.WaitsFor)
	f.WantThumbnails(ctx, map[string]Content{created.ID: c})
	return versionFromEnt(created, true), nil
}

// NoteVersion says that a user gave a file a new version. Call it after the commit.
func (f *FSOps) NoteVersion(ctx context.Context, userID, fileID string) {
	f.noteEdited(ctx, userID, fileID)
	if f.VersionAdded != nil {
		f.VersionAdded(ctx, fileID)
	}
}

// NewVersion is a version to add to an existing file.
type NewVersion struct {
	FileID, VersionID string
	// Base is the version the content was made from. Empty if that isn't known.
	Base string
	// Force replaces the current version even if it isn't Base. It is then marked as
	// replaced without having been seen.
	Force bool
	// LockID names the file's lock. The lock knows the base then, and the current version is
	// replaced as with Force.
	LockID string
	C      Content
}

// AppendVersionTx makes a new version current. It returns the version and the file as it
// was. Without Force or LockID it fails with ErrConflict unless Base is still current,
// and with ErrStorageFull if st has no room.
func AppendVersionTx(ctx context.Context, tx *ent.Tx, st *Storage, tenantID, userID string, nv NewVersion) (*ent.FileVersion, *ent.DriveItem, error) {
	// Under the drive's lock, commits to one file happen one at a time, and their
	// versions' creation times follow commit order.
	item, err := tx.DriveItem.Query().
		Where(driveitem.ID(nv.FileID), driveitem.TenantID(tenantID), driveitem.KindEQ(driveitem.KindFILE)).
		Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil, fmt.Errorf("%w: file not found", ErrNotFound)
	}
	if err != nil {
		return nil, nil, err
	}
	var lock *ent.FileLock
	if nv.LockID != "" {
		if lock, err = savedWithTx(ctx, tx, nv.FileID, nv.LockID); err != nil {
			return nil, nil, err
		}
		nv.Base = lock.BaseVersionID
	} else if current := item.CurrentVersionID; !nv.Force && current != nil && *current != nv.Base {
		return nil, nil, fmt.Errorf("%w: the file changed since version %s", ErrConflict, nv.Base)
	}
	var size int64
	if item.Size != nil {
		size = *item.Size
	}
	if err := st.AddVersion(item.DriveID, size, nv.C.Size); err != nil {
		return nil, nil, err
	}

	// Nothing is written before this, so that the caller can go on with other files if
	// this one is refused.
	if lock != nil {
		if err := tx.FileLock.UpdateOne(lock).SetBaseVersionID(nv.VersionID).Exec(ctx); err != nil {
			return nil, nil, fmt.Errorf("failed to move the lock to the new version: %w", err)
		}
	}
	if current := item.CurrentVersionID; current != nil && *current != nv.Base && nv.Base != "" {
		if err := tx.FileVersion.UpdateOneID(*current).SetReplacedUnseen(true).Exec(ctx); err != nil {
			return nil, nil, fmt.Errorf("failed to mark the replaced version: %w", err)
		}
	}
	if err := tx.DriveItem.UpdateOne(item).
		SetSize(nv.C.Size).
		SetMimeType(nv.C.MimeType).
		SetCurrentVersionID(nv.VersionID).
		SetProcessing(nv.C.WaitsFor != nil).
		SetHasThumbnail(nv.C.Thumbnail != "").
		Exec(ctx); err != nil {
		return nil, nil, err
	}
	created, err := versionCreate(tx, tenantID, nv.FileID, nv.VersionID, nv.C, userID).Save(ctx)
	return created, item, err
}

func FileFromEnt(i *ent.DriveItem, v *ent.FileVersion, caps authz.Capability) (*File, error) {
	ref, err := ParseManifestRef(v.Manifest)
	if err != nil {
		return nil, fmt.Errorf("file %s version %s: %w", i.ID, v.ID, err)
	}
	parent := ""
	if i.ParentID != nil {
		parent = *i.ParentID
	}
	var thumbnail ChunkID
	if hash := deref(v.Thumbnail); hash != "" {
		thumbnail = ChunkID{Hash: hash, Owner: ref.Owner()}
	}
	return &File{
		Caps:      caps,
		ID:        i.ID,
		TenantID:  i.TenantID,
		ParentID:  parent,
		Name:      i.Name,
		Size:      v.Size,
		MimeType:  v.MimeType,
		CreatedAt: i.CreatedAt,
		UpdatedAt: i.UpdatedAt,
		VersionID: v.ID,
		Manifest:  ref,

		Processing: v.WaitsFor != nil,
		Thumbnail:  thumbnail,
	}, nil
}

func versionFromEnt(v *ent.FileVersion, current bool) *FileVersion {
	ref, _ := ParseManifestRef(v.Manifest)
	out := &FileVersion{
		ID:        v.ID,
		FileID:    v.FileID,
		Size:      v.Size,
		MimeType:  v.MimeType,
		Manifest:  ref,
		CreatedAt: v.CreatedAt,
		IsCurrent: current,

		ReplacedUnseen: v.ReplacedUnseen,
	}
	if v.Name != nil {
		out.Name = *v.Name
	}
	if v.CreatedBy != nil {
		out.CreatedBy = *v.CreatedBy
	}
	return out
}

// GetFile retrieves a file at its current version. Requires VIEW. Anonymous
// callers may read publicly shared files.
func (f *FSOps) GetFile(ctx context.Context, p authz.Principal, fileId string) (*File, error) {
	return f.getFile(ctx, p, fileId, "", authz.CapView)
}

// GetFileForDownload retrieves a file and the manifest needed to download it.
// An empty versionID means the current version. Requires DOWNLOAD, which a
// view-only share does not carry. Anonymous callers may download publicly
// shared files, but only their current version.
func (f *FSOps) GetFileForDownload(ctx context.Context, p authz.Principal, fileId, versionID string) (*File, error) {
	return f.getFile(ctx, p, fileId, versionID, authz.CapDownload)
}

func (f *FSOps) getFile(ctx context.Context, p authz.Principal, fileId, versionID string, need authz.Capability) (*File, error) {
	if versionID != "" && p.IsAnonymous() {
		err := fmt.Errorf("%w: sign in to open older versions", ErrForbidden)
		f.Refused(ctx, fileId, err)
		return nil, err
	}
	tenantID, caps, err := f.readAccess(ctx, p, fileId, need)
	if err != nil {
		return nil, err
	}
	i, err := f.db.DriveItem.Query().
		Where(driveitem.ID(fileId), driveitem.TenantID(tenantID), driveitem.KindEQ(driveitem.KindFILE)).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: file not found or access denied", ErrNotFound)
		}
		return nil, fmt.Errorf("failed to fetch file: %w", err)
	}
	if versionID == "" {
		if i.CurrentVersionID == nil {
			return nil, fmt.Errorf("file %s has no content version", i.ID)
		}
		versionID = *i.CurrentVersionID
	}
	v, err := f.db.FileVersion.Query().
		Where(fileversion.ID(versionID), fileversion.FileID(i.ID), fileversion.TenantID(tenantID)).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: version not found", ErrNotFound)
		}
		return nil, fmt.Errorf("failed to fetch file version: %w", err)
	}
	return FileFromEnt(i, v, caps)
}

// Opened tells the audit log that the caller gets the contents of files.
func (f *FSOps) Opened(ctx context.Context, files ...*File) {
	if len(files) == 0 {
		return
	}
	versions := make([]audit.Version, len(files))
	for i, file := range files {
		versions[i] = audit.Version{FileID: file.ID, VersionID: file.VersionID}
	}
	audit.Opened(ctx, f.db.Client, files[0].TenantID, versions...)
}

// Refused tells the audit log that the caller was kept from an item by something else than
// their access to it.
func (f *FSOps) Refused(ctx context.Context, itemID string, err error) {
	audit.RefuseItem(ctx, f.db.Client, itemID, err)
}

// OwnerOf returns whose drive a file is in: a user, or the drive itself if it is a shared
// one. The caller has checked the access to the file.
func (f *FSOps) OwnerOf(ctx context.Context, tenantID, fileID string) (string, error) {
	d, err := f.db.DriveItem.Query().Where(driveitem.ID(fileID), driveitem.TenantID(tenantID)).QueryDrive().Only(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to read the file's drive: %w", err)
	}
	if d.OwnerID != nil {
		return *d.OwnerID, nil
	}
	return d.ID, nil
}

// ListFileVersions returns a file's versions, newest first. Requires VIEW.
func (f *FSOps) ListFileVersions(ctx context.Context, p authz.Principal, fileID string) ([]*FileVersion, error) {
	if _, err := f.requireCaps(ctx, p, fileID, authz.CapView); err != nil {
		return nil, err
	}
	item, err := f.db.DriveItem.Query().
		Where(driveitem.ID(fileID), driveitem.TenantID(p.TenantID), driveitem.KindEQ(driveitem.KindFILE)).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: file not found or access denied", ErrNotFound)
		}
		return nil, err
	}
	rows, err := f.db.FileVersion.Query().
		Where(fileversion.FileID(fileID), fileversion.TenantID(p.TenantID)).
		Order(fileversion.ByCreatedAt(sql.OrderDesc()), fileversion.ByID(sql.OrderDesc())).
		All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*FileVersion, len(rows))
	for i, v := range rows {
		out[i] = versionFromEnt(v, item.CurrentVersionID != nil && *item.CurrentVersionID == v.ID)
	}
	return out, nil
}

// RenameFileVersion sets or clears a version's label. Requires EDIT. A blank
// name clears the label.
func (f *FSOps) RenameFileVersion(ctx context.Context, p authz.Principal, fileID, versionID, name string) (*FileVersion, error) {
	if err := f.Require(ctx, p, fileID, authz.CapEdit); err != nil {
		return nil, err
	}
	label, err := CleanVersionName(name)
	if err != nil {
		return nil, err
	}
	var out *ent.FileVersion
	var current bool
	err = f.changeItem(ctx, p.TenantID, fileID, func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem) error {
		v, err := tx.FileVersion.Query().
			Where(fileversion.ID(versionID), fileversion.FileID(fileID), fileversion.TenantID(p.TenantID)).
			Only(ctx)
		if err != nil {
			if ent.IsNotFound(err) {
				return fmt.Errorf("%w: version not found", ErrNotFound)
			}
			return err
		}
		upd := tx.FileVersion.UpdateOne(v)
		if label == nil {
			upd.ClearName()
		} else {
			upd.SetName(*label)
		}
		details := audit.Details{"version.id": v.ID}
		details.Change("version.name", deref(v.Name), deref(label))
		if err := audit.Items(ctx, tx, audit.VersionNamed, details, item); err != nil {
			return err
		}
		if out, err = upd.Save(ctx); err != nil {
			return err
		}
		current = item.CurrentVersionID != nil && *item.CurrentVersionID == v.ID
		return nil
	})
	if err != nil {
		return nil, err
	}
	return versionFromEnt(out, current), nil
}

// RestoreFileVersion makes an old version's content current again by adding a
// new version that shares its manifest, so history is never rewritten and no
// bytes move. Requires EDIT. name optionally labels the new version.
func (f *FSOps) RestoreFileVersion(ctx context.Context, p authz.Principal, fileID, versionID, name string) (*FileVersion, error) {
	if err := f.Require(ctx, p, fileID, authz.CapEdit); err != nil {
		return nil, err
	}
	label, err := CleanVersionName(name)
	if err != nil {
		return nil, err
	}
	src, err := f.db.FileVersion.Query().
		Where(fileversion.ID(versionID), fileversion.FileID(fileID), fileversion.TenantID(p.TenantID)).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: version not found", ErrNotFound)
		}
		return nil, err
	}
	ref, err := ParseManifestRef(src.Manifest)
	if err != nil {
		return nil, err
	}
	return f.appendVersion(ctx, p, fileID, Content{Size: src.Size, MimeType: src.MimeType, Ref: ref, Name: label, WaitsFor: awaitedBy(src, ref), Thumbnail: deref(src.Thumbnail)},
		audit.Details{"restored.version.id": src.ID})
}

// DeleteFileVersion permanently removes one version from a file's history.
// Requires DELETE. The current version cannot be deleted: make another
// version current first.
//
// Chunk data and manifest pages are not freed here. Copies and restored
// versions share a manifest, and any file may share a chunk, so reclaiming
// them takes the garbage collector. A PurgedVersion row says
// what there is to reclaim.
func (f *FSOps) DeleteFileVersion(ctx context.Context, p authz.Principal, fileID, versionID string) error {
	if err := f.Require(ctx, p, fileID, authz.CapDelete); err != nil {
		return err
	}
	return f.changeItem(ctx, p.TenantID, fileID, func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem) error {
		if item.CurrentVersionID != nil && *item.CurrentVersionID == versionID {
			return fmt.Errorf("%w: the current version cannot be deleted", ErrInvalid)
		}
		version, err := tx.FileVersion.Query().
			Where(fileversion.ID(versionID), fileversion.FileID(fileID), fileversion.TenantID(p.TenantID)).
			Only(ctx)
		if err != nil {
			if ent.IsNotFound(err) {
				return fmt.Errorf("%w: version not found", ErrNotFound)
			}
			return err
		}
		details := audit.Details{"version.id": version.ID, "version.name": deref(version.Name)}
		if err := audit.Items(ctx, tx, audit.VersionDeleted, details, item); err != nil {
			return err
		}
		return purgeVersions(ctx, tx, []*ent.FileVersion{version})
	})
}

// CopyFile copies a file to a new parent folder as a new file at version 1.
// The copy starts from versionID, or from the current version when it is
// empty. Requires DOWNLOAD on the source (copying exposes the content) and
// CREATE on the destination. The copy shares the source's manifest, so no
// chunk data is duplicated. It is as confidential as the source: if the destination is less
// so, it gets the tag itself.
func (f *FSOps) CopyFile(ctx context.Context, p authz.Principal, fileID, versionID, newParentID, newName string) (*File, error) {
	if err := RequireActor(p); err != nil {
		return nil, err
	}
	caps, err := f.authz.CapsMany(ctx, p, []string{fileID, newParentID})
	if err != nil {
		return nil, err
	}
	if err := f.Deny(ctx, fileID, caps[fileID], authz.CapDownload, "source file"); err != nil {
		return nil, err
	}
	if err := f.Deny(ctx, newParentID, caps[newParentID], authz.CapCreate, "destination folder"); err != nil {
		return nil, err
	}

	var copied *File
	var ownTag *string
	var content Content
	err = f.changeAt(ctx, p.TenantID, newParentID, func(ctx context.Context, tx *ent.Tx) error {
		src, err := tx.DriveItem.Query().
			Where(driveitem.ID(fileID), driveitem.TenantID(p.TenantID), driveitem.KindEQ(driveitem.KindFILE)).
			Only(ctx)
		if err != nil {
			if ent.IsNotFound(err) {
				return fmt.Errorf("%w: source file not found", ErrNotFound)
			}
			return err
		}
		dest, err := tx.DriveItem.Query().
			Where(driveitem.ID(newParentID), driveitem.TenantID(p.TenantID), driveitem.KindEQ(driveitem.KindFOLDER)).
			Only(ctx)
		if err != nil {
			if ent.IsNotFound(err) {
				return fmt.Errorf("%w: destination folder not found", ErrNotFound)
			}
			return err
		}

		if versionID == "" {
			if src.CurrentVersionID == nil {
				return fmt.Errorf("file %s has no content version", src.ID)
			}
			versionID = *src.CurrentVersionID
		}
		sv, err := tx.FileVersion.Query().
			Where(fileversion.ID(versionID), fileversion.FileID(src.ID), fileversion.TenantID(p.TenantID)).
			Only(ctx)
		if err != nil {
			if ent.IsNotFound(err) {
				return fmt.Errorf("%w: version not found", ErrNotFound)
			}
			return err
		}
		ref, err := ParseManifestRef(sv.Manifest)
		if err != nil {
			return err
		}

		content = Content{Size: sv.Size, MimeType: sv.MimeType, Ref: ref, WaitsFor: awaitedBy(sv, ref), Thumbnail: deref(sv.Thumbnail)}

		// The copy keeps the source's name unless given another.
		name := newName
		if name == "" {
			name = src.Name
		} else if name, err = CleanName(name); err != nil {
			return err
		}
		st, err := f.Storage(ctx, tx.Client(), p.TenantID, dest.DriveID)
		if err != nil {
			return err
		}
		if err := st.AddFile(dest.DriveID, sv.Size); err != nil {
			return err
		}
		if err := st.Save(ctx, tx); err != nil {
			return err
		}
		fileID, newVersionID := nanoid.Must(), nanoid.Must()
		if _, err := CreateFilesTx(ctx, tx, dest.TenantID, p.UserID, []NewFile{{
			FileID: fileID, VersionID: newVersionID, DriveID: dest.DriveID, ParentID: dest.ID, Name: name,
			C: content,
		}}); err != nil {
			return err
		}
		keep, err := f.tagToKeep(ctx, tx, p.TenantID, src.ID, dest.ID)
		if err != nil {
			return err
		}
		if keep != nil {
			if err := tx.DriveItem.UpdateOneID(fileID).SetTagID(keep.ID).Exec(ctx); err != nil {
				return err
			}
		}
		item, err := tx.DriveItem.Get(ctx, fileID)
		if err != nil {
			return err
		}
		v, err := tx.FileVersion.Get(ctx, newVersionID)
		if err != nil {
			return err
		}
		details := inFolder(dest)
		details["source.id"], details["source.name"], details["source.version.id"] = src.ID, src.Name, sv.ID
		if err := audit.Items(ctx, tx, audit.FileCopied, details, item); err != nil {
			return err
		}
		ownTag = item.TagID
		copied, err = FileFromEnt(item, v, caps[newParentID])
		return err
	})
	if err != nil {
		return nil, err
	}
	f.CheckArrived(ctx, content.WaitsFor)
	f.WantThumbnails(ctx, map[string]Content{copied.VersionID: content})
	return copied, f.label(ctx, p.TenantID, []labeled{{id: copied.ID, parentID: copied.ParentID, ownTag: ownTag, out: &copied.Labels}})
}

// Chunks reads chunks from a manifest by chunk index. The ref must come from a
// File or FileVersion the caller was authorized to read.
func (f *FSOps) Chunks(ctx context.Context, ref ManifestRef, first, count int) ([]ChunkID, error) {
	return f.manifests.Chunks(ctx, ref, first, count)
}
