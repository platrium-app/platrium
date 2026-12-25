package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// FileLock says that a file is being worked on. A file has one at most. One that has ended
// stays for a while, for whoever comes back to it (see fsops.TakeLock).
type FileLock struct{ ent.Schema }

func (FileLock) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}} }

func (FileLock) Fields() []ent.Field {
	return []ent.Field{
		field.String("file_id").MaxLen(idLen).SchemaType(idType).Immutable().Unique(),
		// Chosen by whoever takes the lock. People who work on a file together share it.
		field.String("lock_id").MaxLen(1024).NotEmpty().Immutable(),
		// Who took it, and with what, such as the name of an editor.
		field.String("user_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		field.String("holder").MaxLen(nameLen).Immutable(),
		// The version that the next save with this lock is made from.
		field.String("base_version_id").MaxLen(idLen).SchemaType(idType),
		field.Time("ends_at").SchemaType(timestampType),
	}
}

func (FileLock) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("user", User.Type).Ref("file_locks").
			Field("user_id").Unique().Required().Immutable(),
		edge.From("file", DriveItem.Type).Ref("lock").
			Field("file_id").Unique().Required().Immutable(),
	}
}

func (FileLock) Indexes() []ent.Index {
	return []ent.Index{index.Fields("ends_at")}
}
