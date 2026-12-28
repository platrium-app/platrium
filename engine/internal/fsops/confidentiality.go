package fsops

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/confidentialitytag"
	"platrium/internal/infra/db/ent/driveitem"
)

// Color is a color that people can choose, for folders and tags. Each app has its own
// shade for it.
type Color string

const (
	Red    Color = "RED"
	Orange Color = "ORANGE"
	Yellow Color = "YELLOW"
	Green  Color = "GREEN"
	Teal   Color = "TEAL"
	Blue   Color = "BLUE"
	Purple Color = "PURPLE"
	Pink   Color = "PINK"
	Gray   Color = "GRAY"
)

var colors = []Color{Red, Orange, Yellow, Green, Teal, Blue, Purple, Pink, Gray}

const (
	// maxTags is how many confidentiality tags a tenant can have.
	maxTags = 50
	// maxTagNameLen and maxTagDescriptionLen are in characters.
	maxTagNameLen        = 60
	maxTagDescriptionLen = 1000
)

// Tag is a confidentiality tag of a tenant.
type Tag struct {
	ID          string
	Name        string
	Description string
	Color       Color
	// Level orders the tags: the higher, the more confidential.
	Level int
}

func tagFromEnt(t *ent.ConfidentialityTag) *Tag {
	return &Tag{ID: t.ID, Name: t.Name, Description: t.Description, Color: Color(t.Color), Level: t.Level}
}

// above reports whether t is more confidential than o. No tag is the least.
func (t *Tag) above(o *Tag) bool { return t != nil && (o == nil || t.Level > o.Level) }

// Labels says how confidential an item is.
//
// An item is as confidential as the most confidential of its own tag and those of all
// folders above it. So nothing in a folder is less confidential than the folder, whoever
// adds it, and a tag on something in there can only say more.
type Labels struct {
	Tag *Tag
	// Own is the tag of the item itself.
	Own *Tag
}

// Tags returns a tenant's tags, the least confidential first.
func (f *FSOps) Tags(ctx context.Context, tenantID string) ([]*Tag, error) {
	return listTags(ctx, f.db.ConfidentialityTag, tenantID)
}

func listTags(ctx context.Context, client *ent.ConfidentialityTagClient, tenantID string) ([]*Tag, error) {
	rows, err := client.Query().Where(confidentialitytag.TenantID(tenantID)).
		Order(confidentialitytag.ByLevel(), confidentialitytag.ByID()).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list tags: %w", err)
	}
	out := make([]*Tag, len(rows))
	for i, t := range rows {
		out[i] = tagFromEnt(t)
	}
	return out, nil
}

// TagInput is what an administrator says about a tag.
type TagInput struct {
	Name, Description string
	Color             Color
}

func (in *TagInput) clean() error {
	in.Name, in.Description = strings.TrimSpace(in.Name), strings.TrimSpace(in.Description)
	switch {
	case in.Name == "":
		return fmt.Errorf("%w: a tag needs a name", ErrInvalid)
	case utf8.RuneCountInString(in.Name) > maxTagNameLen:
		return fmt.Errorf("%w: a tag's name can have %d characters", ErrInvalid, maxTagNameLen)
	case utf8.RuneCountInString(in.Description) > maxTagDescriptionLen:
		return fmt.Errorf("%w: a tag's description can have %d characters", ErrInvalid, maxTagDescriptionLen)
	case !slices.Contains(colors, in.Color):
		return fmt.Errorf("%w: unknown color %q", ErrInvalid, in.Color)
	}
	return nil
}

func tagWriteError(err error, name string) error {
	if ent.IsConstraintError(err) {
		return fmt.Errorf("%w: there is a tag named %q already", ErrConflict, name)
	}
	return fmt.Errorf("failed to save the tag: %w", err)
}

// CreateTag adds a tag to a tenant, as the most confidential one. The caller checks that
// the user may.
func (f *FSOps) CreateTag(ctx context.Context, tenantID string, in TagInput) (*Tag, error) {
	if err := in.clean(); err != nil {
		return nil, err
	}
	var created *ent.ConfidentialityTag
	err := f.db.WithTx(ctx, func(tx *ent.Tx) error {
		tags, err := listTags(ctx, tx.ConfidentialityTag, tenantID)
		if err != nil {
			return err
		}
		if len(tags) >= maxTags {
			return fmt.Errorf("%w: an organization can have %d tags", ErrInvalid, maxTags)
		}
		level := 1
		if len(tags) > 0 {
			level = tags[len(tags)-1].Level + 1
		}
		created, err = tx.ConfidentialityTag.Create().SetTenantID(tenantID).SetLevel(level).
			SetName(in.Name).SetNameKey(strings.ToLower(in.Name)).
			SetDescription(in.Description).SetColor(string(in.Color)).Save(ctx)
		if err != nil {
			return tagWriteError(err, in.Name)
		}
		audit.InTx(ctx, tx, audit.Event{Action: audit.TagCreated, Item: tagParty(created)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return tagFromEnt(created), nil
}

// UpdateTag changes what a tag is called and looks like. The caller checks that the user
// may.
func (f *FSOps) UpdateTag(ctx context.Context, tenantID, tagID string, in TagInput) (*Tag, error) {
	if err := in.clean(); err != nil {
		return nil, err
	}
	var saved *ent.ConfidentialityTag
	err := f.db.WithTx(ctx, func(tx *ent.Tx) error {
		row, err := loadTag(ctx, tx, tenantID, tagID)
		if err != nil {
			return err
		}
		saved, err = tx.ConfidentialityTag.UpdateOneID(tagID).SetName(in.Name).SetNameKey(strings.ToLower(in.Name)).
			SetDescription(in.Description).SetColor(string(in.Color)).Save(ctx)
		if err != nil {
			return tagWriteError(err, in.Name)
		}
		e := audit.Event{Action: audit.TagChanged, Item: tagParty(saved), Details: audit.Details{}}
		e.Details.Change("name", row.Name, saved.Name)
		e.Details.Change("description", row.Description, saved.Description)
		e.Details.Change("color", row.Color, saved.Color)
		if len(e.Details) > 0 {
			audit.InTx(ctx, tx, e)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return tagFromEnt(saved), nil
}

func loadTag(ctx context.Context, tx *ent.Tx, tenantID, tagID string) (*ent.ConfidentialityTag, error) {
	row, err := tx.ConfidentialityTag.Query().
		Where(confidentialitytag.ID(tagID), confidentialitytag.TenantID(tenantID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, fmt.Errorf("%w: tag not found", ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load the tag: %w", err)
	}
	return row, nil
}

// tagParty is what the audit log says about a tag.
func tagParty(t *ent.ConfidentialityTag) audit.Party {
	return audit.Party{Type: "confidentiality_tag", ID: t.ID, Name: t.Name}
}

// OrderTags puts all of a tenant's tags in order, the least confidential first. The caller
// checks that the user may.
func (f *FSOps) OrderTags(ctx context.Context, tenantID string, tagIDs []string) ([]*Tag, error) {
	err := f.db.WithTx(ctx, func(tx *ent.Tx) error {
		tags, err := listTags(ctx, tx.ConfidentialityTag, tenantID)
		if err != nil {
			return err
		}
		have, names := make([]string, len(tags)), map[string]string{}
		for i, t := range tags {
			have[i], names[t.ID] = t.ID, t.Name
		}
		if !slices.Equal(slices.Sorted(slices.Values(have)), slices.Sorted(slices.Values(tagIDs))) {
			return fmt.Errorf("%w: the tags have changed, load them again", ErrConflict)
		}
		inOrder := func(ids []string) (out []string) {
			for _, id := range ids {
				out = append(out, names[id])
			}
			return out
		}
		e := audit.Event{Action: audit.TagsReordered, Item: audit.Party{Type: "confidentiality_tag"}, Details: audit.Details{}}
		e.Details.Change("order", inOrder(have), inOrder(tagIDs))
		if len(e.Details) > 0 {
			audit.InTx(ctx, tx, e)
		}
		for i, id := range tagIDs {
			if err := tx.ConfidentialityTag.UpdateOneID(id).SetLevel(i + 1).Exec(ctx); err != nil {
				return fmt.Errorf("failed to order the tags: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return f.Tags(ctx, tenantID)
}

// DeleteTag deletes a tag. The database takes it off everything that has it. The caller
// checks that the user may.
func (f *FSOps) DeleteTag(ctx context.Context, tenantID, tagID string) error {
	return f.db.WithTx(ctx, func(tx *ent.Tx) error {
		row, err := loadTag(ctx, tx, tenantID, tagID)
		if err != nil {
			return err
		}
		audit.InTx(ctx, tx, audit.Event{Action: audit.TagDeleted, Item: tagParty(row)})
		if err := tx.ConfidentialityTag.DeleteOne(row).Exec(ctx); err != nil {
			return fmt.Errorf("failed to delete the tag: %w", err)
		}
		return nil
	})
}

// SetConfidentiality sets an item's own tag, or clears it if tagID is empty. Requires
// EDIT, and MANAGE for a tag that is less confidential than the one it has.
func (f *FSOps) SetConfidentiality(ctx context.Context, p authz.Principal, itemID, tagID string) (*DriveItemRecord, error) {
	caps, err := f.requireCaps(ctx, p, itemID, authz.CapEdit)
	if err != nil {
		return nil, err
	}
	err = f.changeItem(ctx, p.TenantID, itemID, func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem) error {
		tags, err := listTags(ctx, tx.ConfidentialityTag, p.TenantID)
		if err != nil {
			return err
		}
		now, next := findTag(tags, item.TagID), findTag(tags, &tagID)
		switch {
		case tagID != "" && next == nil:
			return fmt.Errorf("%w: tag not found", ErrNotFound)
		case now == next:
			return db.ErrNothingChanged
		case now.above(next) && !caps.Has(authz.CapManage):
			return fmt.Errorf("%w: only someone who manages this item can make it less confidential", ErrForbidden)
		}
		if err := audit.Change(ctx, tx, audit.ItemTagged, "tag", now.name(), next.name(), item); err != nil {
			return err
		}
		if next == nil {
			return tx.DriveItem.UpdateOne(item).ClearTagID().Exec(ctx)
		}
		return tx.DriveItem.UpdateOne(item).SetTagID(tagID).Exec(ctx)
	})
	if err != nil {
		return nil, err
	}
	return f.GetItem(ctx, p, itemID)
}

// SetFolderColor gives a folder a color, or none if it is empty. Requires EDIT.
func (f *FSOps) SetFolderColor(ctx context.Context, p authz.Principal, folderID string, color Color) (*DriveItemRecord, error) {
	if color != "" && !slices.Contains(colors, color) {
		return nil, fmt.Errorf("%w: unknown color %q", ErrInvalid, color)
	}
	if err := f.Require(ctx, p, folderID, authz.CapEdit); err != nil {
		return nil, err
	}
	err := f.changeItem(ctx, p.TenantID, folderID, func(ctx context.Context, tx *ent.Tx, item *ent.DriveItem) error {
		if item.Kind != driveitem.KindFOLDER || item.ParentID == nil {
			return fmt.Errorf("%w: only folders have a color", ErrInvalid)
		}
		if err := audit.Change(ctx, tx, audit.FolderColored, "color", deref(item.Color), color, item); err != nil {
			return err
		}
		if color == "" {
			return tx.DriveItem.UpdateOne(item).ClearColor().Exec(ctx)
		}
		return tx.DriveItem.UpdateOne(item).SetColor(string(color)).Exec(ctx)
	})
	if err != nil {
		return nil, err
	}
	return f.GetItem(ctx, p, folderID)
}

func (t *Tag) name() string {
	if t == nil {
		return ""
	}
	return t.Name
}

func findTag(tags []*Tag, id *string) *Tag {
	if id == nil {
		return nil
	}
	if i := slices.IndexFunc(tags, func(t *Tag) bool { return t.ID == *id }); i >= 0 {
		return tags[i]
	}
	return nil
}

// labeled is an item whose labels have to be found out.
type labeled struct {
	id, parentID string // parentID is empty for a drive
	ownTag       *string
	out          *Labels
}

func labelRecords(records ...*DriveItemRecord) []labeled {
	out := make([]labeled, len(records))
	for i, r := range records {
		out[i] = labeled{id: r.ID, parentID: deref(r.ParentID), ownTag: r.tagID, out: &r.Labels}
	}
	return out
}

func labelFolders(folders ...*Folder) []labeled {
	out := make([]labeled, len(folders))
	for i, r := range folders {
		out[i] = labeled{id: r.ID, parentID: deref(r.ParentID), ownTag: r.tagID, out: &r.Labels}
	}
	return out
}

func deref[T any](v *T) (zero T) {
	if v == nil {
		return zero
	}
	return *v
}

// label fills in the labels of items of one tenant. It costs one small query if the tenant
// has no tags, and two more for any number of items if it does.
func (f *FSOps) label(ctx context.Context, tenantID string, items []labeled) error {
	if len(items) == 0 {
		return nil
	}
	tags, err := f.Tags(ctx, tenantID)
	if err != nil || len(tags) == 0 {
		return err
	}
	var parents []string
	for _, it := range items {
		if it.parentID != "" {
			parents = append(parents, it.parentID)
		}
	}
	parents = slices.Compact(slices.Sorted(slices.Values(parents)))
	tagOf := map[string]*Tag{}
	chains, err := f.AncestorIDs(ctx, tenantID, parents)
	if err != nil {
		return err
	}
	var folders []string
	for _, chain := range chains {
		folders = append(folders, chain...)
	}
	folders = slices.Compact(slices.Sorted(slices.Values(folders)))
	for chunk := range slices.Chunk(folders, chainBatch) {
		rows, err := f.db.DriveItem.Query().Where(driveitem.IDIn(chunk...), driveitem.TagIDNotNil()).
			Select(driveitem.FieldID, driveitem.FieldTagID).All(ctx)
		if err != nil {
			return fmt.Errorf("failed to load the tags of folders: %w", err)
		}
		for _, r := range rows {
			tagOf[r.ID] = findTag(tags, r.TagID)
		}
	}
	for _, it := range items {
		it.out.Own = findTag(tags, it.ownTag)
		it.out.Tag = it.out.Own
		for _, id := range chains[it.parentID] {
			if t := tagOf[id]; t.above(it.out.Tag) {
				it.out.Tag = t
			}
		}
	}
	return nil
}

// tagToKeep returns the tag that an item needs to stay as confidential as it is when it
// goes, or is copied, into a folder. It is nil if the folder is as confidential already, or
// the item's own tag says it.
func (f *FSOps) tagToKeep(ctx context.Context, tx *ent.Tx, tenantID, itemID, folderID string) (*Tag, error) {
	tags, err := listTags(ctx, tx.ConfidentialityTag, tenantID)
	if err != nil || len(tags) == 0 {
		return nil, err
	}
	most := func(id string) (*Tag, error) {
		chain, err := f.ancestorIDs(ctx, tx, tenantID, id)
		if err != nil || len(chain) == 0 {
			return nil, err
		}
		rows, err := tx.DriveItem.Query().Where(driveitem.IDIn(chain...), driveitem.TagIDNotNil()).
			Select(driveitem.FieldTagID).Strings(ctx)
		if err != nil {
			return nil, err
		}
		var top *Tag
		for _, id := range rows {
			if t := findTag(tags, &id); t.above(top) {
				top = t
			}
		}
		return top, nil
	}
	now, err := most(itemID)
	if err != nil {
		return nil, err
	}
	there, err := most(folderID)
	if err != nil || !now.above(there) {
		return nil, err
	}
	return now, nil
}
