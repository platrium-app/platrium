package graphql

import (
	"context"
	"log"
	"time"

	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/identity"
	"platrium/internal/notifications/events"
)

// TODO: Too many helpers, organize this!
func (r *Resolver) resolveItemPath(ctx context.Context, itemID string) ([]*Folder, error) {
	p, err := r.Actors.PrincipalOrAnonymous(ctx)
	if err != nil {
		return nil, err
	}
	folders, err := r.FSOps.GetItemPath(ctx, p, itemID)
	if err != nil {
		return nil, err
	}
	return mapFsopsFolders(folders), nil
}

func mapFolderRecord(f *fsops.Folder) *Folder {
	return &Folder{
		ID:        f.ID,
		ParentID:  f.ParentID,
		Name:      f.Name,
		Type:      DriveItemTypeFolder,
		CreatedAt: f.CreatedAt,
		UpdatedAt: f.UpdatedAt,

		MyCapabilities: f.Caps.Verbs(),
	}
}

func mapFsopsFolders(fsopsFolders []*fsops.Folder) []*Folder {
	var folders []*Folder
	for _, f := range fsopsFolders {
		folderType := DriveItemTypeFolder
		folders = append(folders, &Folder{
			ID:        f.ID,
			ParentID:  f.ParentID,
			Name:      f.Name,
			Type:      folderType,
			CreatedAt: f.CreatedAt,
			UpdatedAt: f.UpdatedAt,

			MyCapabilities: f.Caps.Verbs(),
		})
	}
	return folders
}

func mapDriveItemRecord(item *fsops.DriveItemRecord) DriveItem {
	if item.IsFolder() {
		return &Folder{
			ID:        item.ID,
			ParentID:  item.ParentID,
			Name:      item.Name,
			Type:      DriveItemTypeFolder,
			CreatedAt: item.CreatedAt,
			UpdatedAt: item.UpdatedAt,

			MyCapabilities: item.Caps.Verbs(),
		}
	} else {
		var size int64
		if item.Size != nil {
			size = *item.Size
		}
		mime := "application/octet-stream"
		if item.MimeType != nil {
			mime = *item.MimeType
		}
		pid := ""
		if item.ParentID != nil {
			pid = *item.ParentID
		}
		var versionID string
		if item.VersionID != nil {
			versionID = *item.VersionID
		}
		return &File{
			ID:        item.ID,
			ParentID:  pid,
			Name:      item.Name,
			Type:      DriveItemTypeFile,
			Size:      size,
			MimeType:  mime,
			VersionID: versionID,
			CreatedAt: item.CreatedAt,
			UpdatedAt: item.UpdatedAt,

			MyCapabilities: item.Caps.Verbs(),
		}
	}
}

func mapFileRecord(file *fsops.File) *File {
	if file == nil {
		return nil
	}
	return &File{
		ID:        file.ID,
		ParentID:  file.ParentID,
		Name:      file.Name,
		Type:      DriveItemTypeFile,
		Size:      file.Size,
		MimeType:  file.MimeType,
		VersionID: file.VersionID,
		CreatedAt: file.CreatedAt,
		UpdatedAt: file.UpdatedAt,

		MyCapabilities: file.Caps.Verbs(),
	}
}

func MapPublicTenantAuthConfig(cfg *identity.PublicTenantAuthConfig) *TenantAuthConfig {
	if cfg == nil {
		return nil
	}
	var providers []*IdpProvider
	for _, p := range cfg.Providers {
		providers = append(providers, &IdpProvider{
			ID:   p.ID,
			Name: p.Name,
			Type: p.Type,
		})
	}
	return &TenantAuthConfig{
		TenantID:     cfg.TenantID,
		Name:         cfg.Name,
		Alias:        cfg.Alias,
		DefaultIdpID: cfg.DefaultIdpID,
		Providers:    providers,
	}
}

// mapDrive maps a drive to the folder that represents its root.
func mapDrive(d *fsops.Drive) *Folder {
	driveType := DriveTypePrivate
	if d.Type == fsops.DriveTypeShared {
		driveType = DriveTypeShared
	}
	var quota *int64
	if d.StorageQuota > 0 {
		q := d.StorageQuota
		quota = &q
	}
	return &Folder{
		ID:   d.ID,
		Name: d.Name,
		Type: DriveItemTypeFolder,
		DriveMetadata: &DriveMetadata{
			DriveType:    driveType,
			StorageUsed:  d.StorageUsed,
			StorageQuota: quota,
		},
		MyCapabilities: d.Caps.Verbs(),
		CreatedAt:      d.CreatedAt,
		UpdatedAt:      d.CreatedAt,
	}
}

func mapFileVersion(v *fsops.FileVersion) *FileVersion {
	out := &FileVersion{
		ID:        v.ID,
		Size:      v.Size,
		MimeType:  v.MimeType,
		CreatedAt: v.CreatedAt,
		IsCurrent: v.IsCurrent,

		ReplacedUnseen: v.ReplacedUnseen,
	}
	if v.Name != "" {
		out.Name = &v.Name
	}
	if v.CreatedBy != "" {
		out.CreatedBy = &v.CreatedBy
	}
	return out
}

// publishFileUpdated tells the caller's clients that a file changed, so they
// refresh it. It is best effort: the change has already been made.
func (r *Resolver) publishFileUpdated(ctx context.Context, p authz.Principal, fileID string) {
	item, err := r.FSOps.GetItem(ctx, p, fileID)
	if err != nil {
		return
	}
	r.Broker.Publish(ctx, []string{p.UserID}, events.DriveEvent{
		EventType: events.EventUpdated,
		ItemID:    fileID,
		ParentID:  item.ParentID,
		Timestamp: time.Now(),
	})
}

// publishBulk tells the caller's clients about every item that a bulk call did
// change, in one event, so that they read their lists again once.
func (r *Resolver) publishBulk(ctx context.Context, p authz.Principal, what events.DriveEventType, ids []string, failed fsops.BulkErrors) {
	var changed []string
	for _, id := range ids {
		if failed[id] == nil {
			changed = append(changed, id)
		}
	}
	if len(changed) == 0 {
		return
	}
	event := events.DriveEvent{EventType: what, ItemID: changed[0], Timestamp: time.Now()}
	if what == events.EventDeleted {
		event.DeletedIDs = changed
	}
	r.Broker.Publish(ctx, []string{p.UserID}, event)
}

// itemFailures lists what went wrong in a bulk call, in the order it was asked.
func itemFailures(ids []string, failed fsops.BulkErrors) []*ItemFailure {
	out := []*ItemFailure{}
	for _, id := range ids {
		err := failed[id]
		if err == nil {
			continue
		}
		failure := &ItemFailure{ID: id, Code: errorCode(err), Message: err.Error()}
		if failure.Code == "" {
			log.Printf("bulk change: item %s: %v", id, err)
			failure.Code, failure.Message = "INTERNAL", "something went wrong"
		}
		out = append(out, failure)
	}
	return out
}

// maxTrashPage bounds how much of a drive's trash one request lists.
const maxTrashPage = 200

func mapTrashedItem(t *fsops.TrashedItem) *TrashedItem {
	out := &TrashedItem{Item: mapDriveItemRecord(t.Item), TrashedAt: t.TrashedAt, PurgeAfter: t.PurgeAfter}
	if t.TrashedBy != "" {
		out.TrashedBy = &t.TrashedBy
	}
	return out
}
