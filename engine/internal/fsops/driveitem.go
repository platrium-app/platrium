package fsops

import (
	"context"
	"fmt"
	"slices"
	"time"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
)

// Item kinds, as stored in drive_items.kind.
const (
	KindFolder = "FOLDER"
	KindFile   = "FILE"
)

// listBatch is how many children are read per round when filtering a folder
// listing by visibility.
const listBatch = 100

type DriveItemRecord struct {
	ID       string  `json:"id"`
	TenantID string  `json:"tenant_id"`
	DriveID  string  `json:"drive_id"`
	ParentID *string `json:"parent_id,omitempty"`
	Name     string  `json:"name"`
	Kind     string  `json:"kind"` // KindFolder or KindFile
	Size     *int64  `json:"size,omitempty"`
	MimeType *string `json:"mime_type,omitempty"`
	// VersionID identifies a file's current version. Nil for folders.
	VersionID *string `json:"version_id,omitempty"`
	// Processing is as in File.
	Processing bool `json:"processing"`
	// HasThumbnail says that there is one that the caller may see.
	HasThumbnail bool      `json:"has_thumbnail"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	// Caps is what the calling principal may do with the item, so clients can
	// show or hide actions without guessing. Zero when not computed.
	Caps authz.Capability `json:"-"`
	// Color is a folder's, or empty.
	Color Color `json:"-"`
	// Labels is set by the functions of this package that return items to the API.
	Labels Labels `json:"-"`
	tagID  *string
}

// IsFolder reports whether the item is a folder (including a drive root).
func (r *DriveItemRecord) IsFolder() bool { return r.Kind == KindFolder }

func recordFromEnt(i *ent.DriveItem, caps authz.Capability) *DriveItemRecord {
	return &DriveItemRecord{
		Caps:      caps,
		ID:        i.ID,
		TenantID:  i.TenantID,
		DriveID:   i.DriveID,
		ParentID:  i.ParentID,
		Name:      i.Name,
		Kind:      string(i.Kind),
		Size:      i.Size,
		MimeType:  i.MimeType,
		VersionID: i.CurrentVersionID,

		Processing:   i.Processing,
		HasThumbnail: i.HasThumbnail && caps.Has(authz.CapDownload),

		CreatedAt: i.CreatedAt,
		UpdatedAt: i.UpdatedAt,
		Color:     Color(deref(i.Color)),
		tagID:     i.TagID,
	}
}

// GetItem fetches a single item by ID. Requires VIEW. Anonymous callers may
// read items that are shared publicly.
func (f *FSOps) GetItem(ctx context.Context, p authz.Principal, itemId string) (*DriveItemRecord, error) {
	tenantID, caps, err := f.readAccess(ctx, p, itemId, authz.CapView)
	if err != nil {
		return nil, err
	}
	i, err := f.db.DriveItem.Query().
		Where(driveitem.ID(itemId), driveitem.TenantID(tenantID)).
		Only(ctx)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, fmt.Errorf("%w: item not found or access denied", ErrNotFound)
		}
		return nil, fmt.Errorf("failed to fetch item: %w", err)
	}
	out := recordFromEnt(i, caps)
	return out, f.label(ctx, tenantID, labelRecords(out))
}

// GetItems fetches several items in one round trip, skipping any the actor
// cannot see (LIST). The result follows the order of ids. Signed-in callers only.
func (f *FSOps) GetItems(ctx context.Context, p authz.Principal, ids []string) ([]*DriveItemRecord, error) {
	if err := RequireActor(p); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	caps, err := f.authz.CapsMany(ctx, p, ids)
	if err != nil {
		return nil, err
	}
	rows, err := f.db.DriveItem.Query().
		Where(driveitem.IDIn(ids...), driveitem.TenantID(p.TenantID)).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch items: %w", err)
	}
	byID := make(map[string]*ent.DriveItem, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}

	out := make([]*DriveItemRecord, 0, len(ids))
	for _, id := range ids {
		if r, ok := byID[id]; ok && caps[id] != 0 && caps[id].Has(authz.CapList) {
			out = append(out, recordFromEnt(r, caps[id]))
		}
	}
	if err := f.label(ctx, p.TenantID, labelRecords(out...)); err != nil {
		return nil, err
	}
	return out, nil
}

// GetItemPath returns the folders above an item, root first, for breadcrumbs.
// The item itself is not included. Requires LIST on the item.
//
// A user who was given access to a folder deep in a tree must not learn the
// names of the folders above it, so the path starts at the topmost ancestor in
// the unbroken run of visible ones above the item.
func (f *FSOps) GetItemPath(ctx context.Context, p authz.Principal, itemId string) ([]*Folder, error) {
	tenantID, _, err := f.readAccess(ctx, p, itemId, authz.CapList)
	if err != nil {
		return nil, err
	}
	paths, err := f.paths(ctx, p, tenantID, []string{itemId})
	return paths[itemId], err
}

// ItemPaths is GetItemPath for many items that the actor can open.
func (f *FSOps) ItemPaths(ctx context.Context, p authz.Principal, itemIDs []string) (map[string][]*Folder, error) {
	if err := RequireActor(p); err != nil {
		return nil, err
	}
	return f.paths(ctx, p, p.TenantID, itemIDs)
}

func (f *FSOps) paths(ctx context.Context, p authz.Principal, tenantID string, itemIDs []string) (map[string][]*Folder, error) {
	chains, err := f.AncestorIDs(ctx, tenantID, itemIDs)
	if err != nil {
		return nil, err
	}
	var ancestors []string
	for id, chain := range chains {
		chains[id] = chain[1:] // drop the item itself; nearest parent first
		ancestors = append(ancestors, chain[1:]...)
	}
	ancestors = slices.Compact(slices.Sorted(slices.Values(ancestors)))
	caps, err := f.authz.CapsMany(ctx, p, ancestors)
	if err != nil {
		return nil, err
	}
	visible := slices.DeleteFunc(ancestors, func(id string) bool { return caps[id] == 0 || !caps[id].Has(authz.CapList) })

	byID := make(map[string]*Folder, len(visible))
	folders := make([]*Folder, 0, len(visible))
	for chunk := range slices.Chunk(visible, chainBatch) {
		rows, err := f.db.DriveItem.Query().
			Where(driveitem.IDIn(chunk...), driveitem.TenantID(tenantID), driveitem.KindEQ(driveitem.KindFOLDER)).
			All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to load path folders: %w", err)
		}
		for _, r := range rows {
			byID[r.ID] = folderFromEnt(r, caps[r.ID])
			folders = append(folders, byID[r.ID])
		}
	}
	paths := make(map[string][]*Folder, len(itemIDs))
	for _, id := range itemIDs {
		paths[id] = []*Folder{}
		for _, above := range chains[id] {
			if byID[above] == nil {
				break
			}
			paths[id] = append(paths[id], byID[above])
		}
		slices.Reverse(paths[id]) // root first
	}
	return paths, f.label(ctx, tenantID, labelFolders(folders...))
}

// listable keeps the children p may see and returns the capabilities p holds
// on each of them. One batched check covers the whole page.
func (f *FSOps) listable(ctx context.Context, p authz.Principal, rows []*ent.DriveItem) ([]*ent.DriveItem, map[string]authz.Capability, error) {
	if len(rows) == 0 {
		return nil, nil, nil
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	caps, err := f.authz.CapsMany(ctx, p, ids)
	if err != nil {
		return nil, nil, err
	}

	out := make([]*ent.DriveItem, 0, len(rows))
	for _, r := range rows {
		if caps[r.ID] != 0 && caps[r.ID].Has(authz.CapList) {
			out = append(out, r)
		}
	}
	return out, caps, nil
}

// GetFolderContents lists the direct children of a folder with cursor
// pagination. Requires LIST on the folder; children restricted from it are
// left out, and pages are still filled to the requested size.
func (f *FSOps) GetFolderContents(ctx context.Context, p authz.Principal, folderId string, l Listing) ([]*DriveItemRecord, error) {
	tenantID, _, err := f.readAccess(ctx, p, folderId, authz.CapList)
	if err != nil {
		return nil, err
	}
	after, err := l.parseCursor()
	if err != nil {
		return nil, err
	}

	batch := max(l.Limit, listBatch)
	items := make([]*DriveItemRecord, 0, l.Limit)
	for _, kind := range l.kinds() {
		if after != nil && after.Kind != "" && after.Kind != kind {
			continue // those were on the pages before
		}
		order := l.orderOf(kind)
		for len(items) < l.Limit {
			q := f.db.DriveItem.Query().
				Where(driveitem.TenantID(tenantID), driveitem.ParentID(folderId), driveitem.TrashedAtIsNil())
			if kind != "" {
				q = q.Where(driveitem.KindEQ(driveitem.Kind(kind)))
			}
			if after != nil {
				q = q.Where(order.after(*after))
			}
			rows, err := q.Order(order.by()...).Limit(batch).All(ctx)
			if err != nil {
				return nil, fmt.Errorf("failed to list folder contents: %w", err)
			}
			visible, caps, err := f.listable(ctx, p, rows)
			if err != nil {
				return nil, err
			}
			for _, r := range visible[:min(len(visible), l.Limit-len(items))] {
				items = append(items, recordFromEnt(r, caps[r.ID]))
			}
			if len(rows) < batch {
				break
			}
			last := placeOf(rows[len(rows)-1])
			after = &last
		}
		if len(items) == l.Limit {
			break
		}
		after = nil // the next kind starts at its beginning
	}
	return items, f.label(ctx, tenantID, labelRecords(items...))
}

// GetFolderContentsTotalCount counts the children of a folder the actor may
// see, of one kind if it is set. Requires LIST on the folder. Inheriting children are
// counted in one query; only the usually few restricted ones are checked individually.
func (f *FSOps) GetFolderContentsTotalCount(ctx context.Context, p authz.Principal, folderId, kind string) (int, error) {
	tenantID, _, err := f.readAccess(ctx, p, folderId, authz.CapList)
	if err != nil {
		return 0, err
	}

	children := func(inherit bool) *ent.DriveItemQuery {
		q := f.db.DriveItem.Query().
			Where(driveitem.TenantID(tenantID), driveitem.ParentID(folderId), driveitem.InheritPerms(inherit), driveitem.TrashedAtIsNil())
		if kind != "" {
			q = q.Where(driveitem.KindEQ(driveitem.Kind(kind)))
		}
		return q
	}
	inheriting, err := children(true).Count(ctx)
	if err != nil {
		return 0, err
	}
	restricted, err := children(false).All(ctx)
	if err != nil {
		return 0, err
	}
	visible, _, err := f.listable(ctx, p, restricted)
	if err != nil {
		return 0, err
	}
	return inheriting + len(visible), nil
}

// inFolder says in an event where something is.
func inFolder(folder *ent.DriveItem) audit.Details {
	return audit.Details{"folder.id": folder.ID, "folder.name": folder.Name}
}

// RenameItem renames a file or folder. Requires EDIT.
func (f *FSOps) RenameItem(ctx context.Context, p authz.Principal, itemID string, newName string) (*DriveItemRecord, error) {
	newName, err := CleanName(newName)
	if err != nil {
		return nil, err
	}
	if err := f.Require(ctx, p, itemID, authz.CapEdit); err != nil {
		return nil, err
	}

	// updated_at is bumped by the schema on every update.
	err = f.changeItem(ctx, p.TenantID, itemID, func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem) error {
		if err := audit.Change(ctx, tx, audit.ItemRenamed, "name", item.Name, newName, item); err != nil {
			return err
		}
		return tx.DriveItem.UpdateOne(item).SetName(newName).Exec(ctx)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to rename item: %w", err)
	}

	return f.GetItem(ctx, p, itemID)
}

// MoveItem moves an item to a new parent folder within the same drive.
// Requires MOVE on the item and CREATE on the destination. The item stays as confidential
// as it was: if the destination is less so, it gets the tag itself.
//
// The drive's lock keeps two concurrent moves from combining into a cycle (A into B
// while B goes into A).
func (f *FSOps) MoveItem(ctx context.Context, p authz.Principal, itemID string, newParentID string) (*DriveItemRecord, error) {
	if itemID == newParentID {
		return nil, fmt.Errorf("%w: cannot move an item into itself", ErrInvalid)
	}
	if err := RequireActor(p); err != nil {
		return nil, err
	}
	caps, err := f.authz.CapsMany(ctx, p, []string{itemID, newParentID})
	if err != nil {
		return nil, err
	}
	if err := f.Deny(ctx, itemID, caps[itemID], authz.CapMove, "item"); err != nil {
		return nil, err
	}
	if err := f.Deny(ctx, newParentID, caps[newParentID], authz.CapCreate, "new parent"); err != nil {
		return nil, err
	}
	tenantID := p.TenantID

	err = f.changeItem(ctx, tenantID, itemID, func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem) error {
		if item.ParentID == nil {
			return fmt.Errorf("%w: a drive root cannot be moved", ErrInvalid)
		}

		dest, err := tx.DriveItem.Query().
			Where(driveitem.ID(newParentID), driveitem.TenantID(tenantID)).
			Only(ctx)
		if err != nil {
			if ent.IsNotFound(err) {
				return fmt.Errorf("%w: new parent not found", ErrNotFound)
			}
			return err
		}
		if dest.Kind != driveitem.KindFOLDER {
			return fmt.Errorf("%w: destination must be a folder", ErrInvalid)
		}
		if dest.DriveID != item.DriveID {
			return fmt.Errorf("%w: moving between drives is not supported", ErrInvalid)
		}

		// Cycle check: the destination's ancestor chain must not contain the item.
		chain, err := f.ancestorIDs(ctx, tx, tenantID, dest.ID)
		if err != nil {
			return err
		}
		if slices.Contains(chain, item.ID) {
			return fmt.Errorf("%w: cannot move a folder into itself or its own subfolder", ErrInvalid)
		}
		// Either end may have been put in the trash since access was checked.
		inTrash, err := tx.DriveItem.Query().
			Where(driveitem.IDIn(append(chain, item.ID)...), driveitem.TrashedAtNotNil()).
			Exist(ctx)
		if err != nil {
			return err
		}
		if inTrash {
			return fmt.Errorf("%w: item or destination not found", ErrNotFound)
		}

		was, err := tx.DriveItem.Get(ctx, *item.ParentID)
		if err != nil {
			return err
		}
		details := audit.Details{"folder.id.old": was.ID, "folder.id.new": dest.ID, "folder.old": was.Name, "folder.new": dest.Name}
		if err := audit.Items(ctx, tx, audit.ItemMoved, details, item); err != nil {
			return err
		}
		keep, err := f.tagToKeep(ctx, tx, tenantID, item.ID, dest.ID)
		if err != nil {
			return err
		}
		upd := tx.DriveItem.UpdateOneID(item.ID).SetParentID(dest.ID)
		if keep != nil {
			upd.SetTagID(keep.ID)
		}
		return upd.Exec(ctx)
	})
	if err != nil {
		return nil, err
	}

	return f.GetItem(ctx, p, itemID)
}
