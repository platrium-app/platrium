package graphql

import (
	"context"
	"log"

	"platrium/internal/fsops"
	"platrium/internal/identity"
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

		Color:              mapColor(f.Color),
		Confidentiality:    mapTag(f.Labels.Tag),
		OwnConfidentiality: mapTag(f.Labels.Own),
	}
}

func mapFsopsFolders(fsopsFolders []*fsops.Folder) []*Folder {
	var folders []*Folder
	for _, f := range fsopsFolders {
		folders = append(folders, mapFolderRecord(f))
	}
	return folders
}

// mapColor and mapTag return nil for none.
func mapColor(c fsops.Color) *fsops.Color {
	if c == "" {
		return nil
	}
	return &c
}

func mapTag(t *fsops.Tag) *ConfidentialityTag {
	if t == nil {
		return nil
	}
	return &ConfidentialityTag{ID: t.ID, Name: t.Name, Description: t.Description, Color: t.Color}
}

func mapTags(tags []*fsops.Tag) []*ConfidentialityTag {
	out := make([]*ConfidentialityTag, len(tags))
	for i, t := range tags {
		out[i] = mapTag(t)
	}
	return out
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

			Color:              mapColor(item.Color),
			Confidentiality:    mapTag(item.Labels.Tag),
			OwnConfidentiality: mapTag(item.Labels.Own),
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
			ID:           item.ID,
			ParentID:     pid,
			Name:         item.Name,
			Type:         DriveItemTypeFile,
			Size:         size,
			MimeType:     mime,
			VersionID:    versionID,
			Processing:   item.Processing,
			HasThumbnail: item.HasThumbnail,
			CreatedAt:    item.CreatedAt,
			UpdatedAt:    item.UpdatedAt,

			MyCapabilities: item.Caps.Verbs(),

			Confidentiality:    mapTag(item.Labels.Tag),
			OwnConfidentiality: mapTag(item.Labels.Own),
		}
	}
}

func mapFileRecord(file *fsops.File) *File {
	if file == nil {
		return nil
	}
	return &File{
		ID:           file.ID,
		ParentID:     file.ParentID,
		Name:         file.Name,
		Type:         DriveItemTypeFile,
		Size:         file.Size,
		MimeType:     file.MimeType,
		VersionID:    file.VersionID,
		Processing:   file.Processing,
		HasThumbnail: file.HasThumbnail(),
		CreatedAt:    file.CreatedAt,
		UpdatedAt:    file.UpdatedAt,

		MyCapabilities: file.Caps.Verbs(),

		Confidentiality:    mapTag(file.Labels.Tag),
		OwnConfidentiality: mapTag(file.Labels.Own),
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
	return &Folder{
		ID:             d.ID,
		Name:           d.Name,
		Type:           DriveItemTypeFolder,
		DriveMetadata:  mapDriveMetadata(d.Type, d.Storage),
		MyCapabilities: d.Caps.Verbs(),
		CreatedAt:      d.CreatedAt,
		UpdatedAt:      d.CreatedAt,

		Confidentiality:    mapTag(d.Labels.Tag),
		OwnConfidentiality: mapTag(d.Labels.Own),
	}
}

func mapDriveMetadata(t fsops.DriveType, s fsops.DriveStorage) *DriveMetadata {
	driveType := DriveTypePrivate
	if t == fsops.DriveTypeShared {
		driveType = DriveTypeShared
	}
	return &DriveMetadata{
		DriveType: driveType, StorageUsed: s.Used, VersionsUsed: s.Versions, StorageQuota: s.Limit, CountsVersions: s.CountsVersions,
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

// maxRecentPage bounds how many recent files one request lists.
const maxRecentPage = 100

func tagInput(in ConfidentialityTagInput) fsops.TagInput {
	return fsops.TagInput{Name: in.Name, Description: deref(in.Description, ""), Color: in.Color}
}
