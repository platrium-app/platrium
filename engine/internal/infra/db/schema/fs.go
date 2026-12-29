package schema

import (
	"context"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"

	"platrium/pkg/names"
)

// Drive is the root container of a file tree. Its root folder is a DriveItem
// that shares the drive's ID, so a drive ID can be used anywhere a folder ID
// is accepted and no circular foreign key is needed.
//
// A PRIVATE drive belongs to a user: the owner holds every capability and the
// drive goes when the user does. A SHARED drive belongs to the tenant: nobody
// owns it implicitly, access comes only from grants, and it outlives any member.
type Drive struct{ ent.Schema }

func (Drive) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (Drive) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		// The owning user. Set for PRIVATE drives and NULL for SHARED ones
		// (enforced by a CHECK).
		field.String("owner_id").MaxLen(idLen).SchemaType(idType).Optional().Nillable().Immutable(),
		field.String("name").MaxLen(nameLen).NotEmpty(),
		field.Enum("type").Values("PRIVATE", "SHARED").Immutable(),
		// Lowercased name of a SHARED drive. NULL for private drives. It is
		// unique within the tenant, which makes shared-drive names unique
		// case-insensitively on every backend (UNIQUE ignores NULLs).
		field.String("shared_name_key").MaxLen(nameLen).Optional().Nillable(),
		// The bytes in the current versions of all files, with those in the trash, and in
		// their older versions. Each version counts in full, whatever it shares with others.
		field.Int64("storage_used").Default(0),
		field.Int64("versions_used").Default(0),
		// The drive's own limit. Without one it has the tenant's for drives of its type,
		// unless it is unlimited.
		field.Int64("storage_quota").Optional().Nillable(),
		field.Bool("storage_unlimited").Default(false),
		// Goes up by one in every transaction that changes something in the drive
		// (see db.ChangeDrive). Readers of the change feed ask for what is newer than
		// the number they know.
		field.Int64("generation").Default(1),
		// The oldest generation from which the feed can still say what is gone.
		field.Int64("feed_floor").Default(0),
	}
}

func (Drive) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("tenant", Tenant.Type).Ref("drives").
			Field("tenant_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Restrict)),
		edge.From("owner", User.Type).Ref("owned_drives").
			Field("owner_id").Unique().Immutable().
			Annotations(entsql.OnDelete(entsql.Restrict)),
		edge.To("items", DriveItem.Type),
		edge.To("followers", DriveFollower.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (Drive) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("tenant_id", "owner_id"),
		index.Fields("tenant_id", "shared_name_key").Unique(),
	}
}

func (Drive) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"drive_owner_matches_type":   "type = 'PRIVATE' AND owner_id IS NOT NULL AND shared_name_key IS NULL OR type = 'SHARED' AND owner_id IS NULL AND shared_name_key IS NOT NULL",
			"drive_storage_used_nonneg":  "storage_used >= 0",
			"drive_versions_used_nonneg": "versions_used >= 0",
			"drive_storage_quota":        "storage_quota IS NULL OR storage_quota > 0 AND NOT storage_unlimited",
		}},
	}
}

// DriveItem is a node in a drive's tree: a folder or a file. One table keeps
// the hot paths (list children, move, rename, ancestor walks) single-query.
type DriveItem struct{ ent.Schema }

func (DriveItem) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (DriveItem) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("drive_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		// NULL only for a drive's root folder (whose ID equals the drive ID).
		field.String("parent_id").MaxLen(idLen).SchemaType(idType).Optional().Nillable(),
		field.Enum("kind").Values("FOLDER", "FILE").Immutable(),
		field.String("name").MaxLen(nameLen).NotEmpty(),
		// The name as a search looks for it (see names.Normalize). A hook sets it.
		field.String("search_name").SchemaType(binaryType(nameLen)).Default(""),
		// When false, grants on ancestors stop applying here: the item is
		// restricted to its own grants and the owner.
		field.Bool("inherit_perms").Default(true),

		// Set while the item is in the trash. Only the item that was deleted is
		// marked: everything under a trashed folder is out of reach with it,
		// because the permission check walks the ancestors.
		field.Time("trashed_at").SchemaType(timestampType).Optional().Nillable(),
		// Who put it there. Plain column: it must survive the user.
		field.String("trashed_by").MaxLen(idLen).SchemaType(idType).Optional().Nillable(),
		// Set once a trashed item is being deleted for good. From then on it can
		// be neither seen nor restored, and its row goes after all that is in it.
		field.Time("delete_initiated_at").SchemaType(timestampType).Optional().Nillable(),

		// File-only columns; NULL for folders (enforced by a CHECK).
		field.Int64("size").Optional().Nillable(),
		field.String("mime_type").MaxLen(255).Optional().Nillable(),
		// The version that is the file's current content. It has no foreign
		// key because the version points back at its file; the application
		// sets both in one transaction.
		field.String("current_version_id").MaxLen(idLen).SchemaType(idType).Optional().Nillable(),

		// Whether that version still waits for chunks, which is false for a folder.
		field.Bool("processing").Default(false),
		// Whether that version has a thumbnail, which is false for a folder.
		field.Bool("has_thumbnail").Default(false),

		// The confidentiality tag of the item itself. See fsops.Labels for what it
		// counts as.
		field.String("tag_id").MaxLen(idLen).SchemaType(idType).Optional().Nillable(),
		// Folders only (enforced by a CHECK): one color for everyone, or none.
		field.String("color").MaxLen(16).Optional().Nillable(),

		// The drive's generation in which the item last changed in any way.
		field.Int64("generation").Default(0),
		// The one in which the item last moved, or in which who can reach it last
		// changed. That goes for everything in it too, whose rows stay as they are.
		field.Int64("tree_generation").Default(0),
	}
}

// Hooks keep search_name in step with the name, whoever writes it.
func (DriveItem) Hooks() []ent.Hook {
	return []ent.Hook{func(next ent.Mutator) ent.Mutator {
		return ent.MutateFunc(func(ctx context.Context, m ent.Mutation) (ent.Value, error) {
			if name, ok := m.Field("name"); ok {
				if err := m.SetField("search_name", names.Normalize(name.(string))); err != nil {
					return nil, err
				}
			}
			return next.Mutate(ctx, m)
		})
	}}
}

func (DriveItem) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("drive", Drive.Type).Ref("items").
			Field("drive_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Restrict)),
		// For self-referencing edges ent reads the FK action from the To side.
		edge.To("children", DriveItem.Type).
			Annotations(entsql.OnDelete(entsql.Restrict)).
			From("parent").Field("parent_id").Unique(),
		edge.To("versions", FileVersion.Type),
		edge.From("tag", ConfidentialityTag.Type).Ref("items").
			Field("tag_id").Unique(),
		edge.To("recent_for", RecentItem.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("file_tokens", FileToken.Type).
			Annotations(entsql.OnDelete(entsql.Cascade)),
		edge.To("lock", FileLock.Type).Unique().
			Annotations(entsql.OnDelete(entsql.Cascade)),
	}
}

func (DriveItem) Indexes() []ent.Index {
	return []ent.Index{
		// Folder listing and keyset pagination.
		index.Fields("tenant_id", "parent_id", "id"),
		// The same by name, folders first, as people see it.
		index.Fields("parent_id", "kind", "search_name", "id"),
		// The change feed.
		index.Fields("drive_id", "generation", "id"),
		// A drive's trash.
		index.Fields("drive_id", "trashed_at"),
		// Searching names. It has all that ranking needs, so the rows aren't read. The
		// databases that can also get an index for the middle of names (see nameindex.go).
		index.Fields("drive_id", "search_name", "updated_at", "id"),
		// Taking a deleted tag off its items.
		index.Fields("tag_id"),
		// What has been in the trash for too long.
		index.Fields("trashed_at"),
		// What is being deleted for good, and keyset pagination of it.
		index.Fields("delete_initiated_at", "id"),
	}
}

func (DriveItem) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			// Only a drive's root has no parent, and its ID is the drive's ID.
			"drive_item_root": "parent_id IS NOT NULL OR id = drive_id",
			// A drive itself is never in the trash, and only what is gets deleted for good.
			"drive_item_trash": "trashed_at IS NULL AND delete_initiated_at IS NULL OR trashed_at IS NOT NULL AND parent_id IS NOT NULL",
			// File metadata exists only on files.
			"drive_item_file_columns": "kind = 'FILE' OR (size IS NULL AND mime_type IS NULL AND current_version_id IS NULL)",
			"drive_item_color":        "kind = 'FOLDER' OR color IS NULL",
			"drive_item_size_nonneg":  "size IS NULL OR size >= 0",
		}},
	}
}
