package audit

import (
	"context"
	"errors"
	"log"

	"platrium/internal/apperr"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
)

// Item is what an event says about a file, a folder or a drive.
func Item(i *ent.DriveItem) Party {
	switch {
	case i.Kind == driveitem.KindFILE:
		return Party{Type: "file", ID: i.ID, Name: i.Name}
	case i.ParentID == nil:
		return Party{Type: "drive", ID: i.ID, Name: i.Name}
	}
	return Party{Type: "folder", ID: i.ID, Name: i.Name}
}

func itemEvent(action Action, i *ent.DriveItem, drive *ent.Drive, details Details) Event {
	all := Details{"drive.id": drive.ID, "drive.name": drive.Name}
	for name, value := range details {
		all[name] = value
	}
	return Event{Action: action, TenantID: i.TenantID, Item: Item(i), Details: all}
}

// Items records what a transaction does with items of one drive, as InTx does.
func Items(ctx context.Context, tx *ent.Tx, action Action, details Details, items ...*ent.DriveItem) error {
	if len(items) == 0 || !Wanted(ctx, items[0].TenantID) {
		return nil
	}
	drive, err := tx.Drive.Get(ctx, items[0].DriveID)
	if err != nil {
		return err
	}
	events := make([]Event, len(items))
	for n, i := range items {
		events[n] = itemEvent(action, i, drive, details)
	}
	InTx(ctx, tx, events...)
	return nil
}

// Change is Items for one thing about an item, unless it stays the same.
func Change(ctx context.Context, tx *ent.Tx, action Action, name string, before, after any, item *ent.DriveItem) error {
	details := Details{}
	if details.Change(name, before, after); len(details) == 0 {
		return nil
	}
	return Items(ctx, tx, action, details, item)
}

// Version is a version of a file.
type Version struct{ FileID, VersionID string }

// Opened records that the caller got files of one organization. The server gives links to
// their contents, so it doesn't know what for.
func Opened(ctx context.Context, client *ent.Client, tenantID string, files ...Version) {
	c, on := from(ctx)
	if !on || !c.log.recorder.Wants(tenantID) {
		return
	}
	versions, ids := map[string]string{}, []string{}
	for _, f := range files {
		if c.first(f.FileID + " " + f.VersionID) {
			versions[f.FileID] = f.VersionID
			ids = append(ids, f.FileID)
		}
	}
	if len(ids) == 0 {
		return
	}
	rows, err := client.DriveItem.Query().Where(driveitem.IDIn(ids...)).WithDrive().All(ctx)
	if err != nil {
		log.Printf("audit: that %d files were opened was not recorded: %v", len(ids), err)
		return
	}
	var events []Event
	for _, i := range rows {
		events = append(events, itemEvent(FileOpened, i, i.Edges.Drive, Details{"version.id": versions[i.ID]}))
	}
	Note(ctx, events...)
}

// RefuseItem records that somebody may not use an item, if err says so. Call it outside of
// transactions. An item that doesn't exist is no event.
func RefuseItem(ctx context.Context, client *ent.Client, itemID string, err error) {
	c, on := from(ctx)
	hidden := errors.Is(err, apperr.ErrNotFound)
	if !on || !hidden && !errors.Is(err, apperr.ErrForbidden) {
		return
	}
	load := func() *ent.DriveItem {
		i, err := client.DriveItem.Query().Where(driveitem.ID(itemID)).WithDrive().Only(ctx)
		if err != nil {
			if !ent.IsNotFound(err) {
				log.Printf("audit: a refusal was not recorded: %v", err)
			}
			return nil
		}
		return i
	}
	tenantID, i := c.tenantID, (*ent.DriveItem)(nil)
	if tenantID == "" { // a visitor, whom only the item's organization cares about
		if i = load(); i == nil {
			return
		}
		tenantID = i.TenantID
	}
	refuse(ctx, tenantID, itemID, func() (Event, bool) {
		if i == nil {
			if i = load(); i == nil {
				return Event{}, false
			}
		}
		if i.TenantID != tenantID {
			// Its name is none of their business.
			return Event{Action: ItemRefused, Item: Party{Type: Item(i).Type, ID: itemID}, Reason: "it belongs to another organization"}, true
		}
		e := itemEvent(ItemRefused, i, i.Edges.Drive, nil)
		if e.Reason = err.Error(); hidden {
			e.Reason = "it isn't shared with them, or isn't where they looked for it"
		}
		return e, true
	})
}
