package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// WorkspaceApp is an office app that a tenant's administrators added, in which people
// open files.
type WorkspaceApp struct{ ent.Schema }

func (WorkspaceApp) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (WorkspaceApp) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("name").MaxLen(nameLen).NotEmpty(),
		// How Platrium and the app talk to each other.
		field.String("protocol").MaxLen(16).NotEmpty().Immutable(),
		// Where the app is.
		field.String("url").MaxLen(2048).NotEmpty(),
		field.Bool("enabled").Default(true),
		// What the app opens, as it said at file_types_read_at.
		field.JSON("file_types", []WorkspaceFileType{}),
		field.Time("file_types_read_at").SchemaType(timestampType),
	}
}

// WorkspaceFileType is one kind of file that an app opens. A kind that it can both view and
// edit is there twice.
type WorkspaceFileType struct {
	// Extension is in lower case, without the dot.
	Extension string `json:"extension"`
	// Edit says that Link opens the file for editing, and not only for viewing.
	Edit bool   `json:"edit"`
	Link string `json:"link"`
}

func (WorkspaceApp) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("tenant", Tenant.Type).Ref("workspace_apps").
			Field("tenant_id").Unique().Required().Immutable(),
	}
}

func (WorkspaceApp) Indexes() []ent.Index {
	return []ent.Index{index.Fields("tenant_id", "created_at")}
}
