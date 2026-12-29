package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// FileVersion is one committed upload of a file. Content is immutable: a new
// upload, a restore and a copy each add a version rather than change one. The
// file row (DriveItem.current_version_id) says which version is current.
//
// The chunk list lives in a manifest. Small manifests are stored right here in
// the manifest column; larger ones are paged into the KV store and the column
// holds a reference to them. Either way the column is opaque to SQL.
type FileVersion struct{ ent.Schema }

func (FileVersion) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (FileVersion) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("file_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		// A label the user gives the version, such as "Sent to client".
		field.String("name").MaxLen(nameLen).Optional().Nillable(),
		field.Int64("size").NonNegative().Immutable(),
		field.String("mime_type").MaxLen(255).Immutable(),
		field.Int("chunk_count").NonNegative().Immutable(),
		// Serialized manifest reference. Opaque outside fsops.ManifestStore. It changes only if
		// the tenant gets chunks of its own, and never which bytes they are.
		field.Bytes("manifest"),
		// The KV manifest behind a paged manifest, NULL for an inline one.
		// Versions that share content share it, so counting rows with the same
		// value says whether the pages are still in use.
		field.String("manifest_id").MaxLen(idLen).Optional().Nillable().Immutable(),
		// Set when a save replaced this version without being based on it. Whoever made
		// that save may not have seen what is in here, so it is never thinned out.
		field.Bool("replaced_unseen").Default(false),
		// The last of its chunks that storage hasn't confirmed yet, by hash. NULL once all
		// have arrived. See fsops.WaitsFor.
		field.String("waits_for").MaxLen(64).Optional().Nillable(),
		// Which chunk of the file that is, counted from 0. All after it have arrived, so
		// the search for the next one starts here. NULL when waits_for is.
		field.Int("waits_for_index").NonNegative().Optional().Nillable(),
		// The hash of the chunk that is its thumbnail, whose owner is that of its other chunks.
		// Empty if it has none, and NULL if nobody has tried to make one yet.
		field.String("thumbnail").MaxLen(64).Optional().Nillable(),
		// Who uploaded it. Plain column: it must survive the user.
		field.String("created_by").MaxLen(idLen).SchemaType(idType).Optional().Nillable().Immutable(),
	}
}

func (FileVersion) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("file", DriveItem.Type).Ref("versions").
			Field("file_id").Unique().Required().Immutable().
			Annotations(entsql.OnDelete(entsql.Restrict)),
	}
}

func (FileVersion) Indexes() []ent.Index {
	return []ent.Index{
		// The history of a file, in the order its versions were committed.
		index.Fields("file_id", "created_at"),
		index.Fields("manifest_id"),
		// The files that a chunk is needed for once it arrives.
		index.Fields("waits_for"),
		// Those that nobody has tried to make a thumbnail of.
		index.Fields("thumbnail", "id"),
	}
}
