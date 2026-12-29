package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// PurgedVersion is a file version that was deleted for good. The row is written
// in the transaction that deletes the version, and keeps what is needed to free
// its data later: the version's manifest, which names its chunks. It has no
// foreign keys, because it must outlive the file, the drive and the tenant.
//
// Its ID is the ID of the version.
type PurgedVersion struct{ ent.Schema }

func (PurgedVersion) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}} }

func (PurgedVersion) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Immutable(),
		// These four are copied from the version.
		field.Int("chunk_count").NonNegative().Immutable(),
		field.Bytes("manifest").Immutable(),
		field.String("manifest_id").MaxLen(idLen).Optional().Nillable().Immutable(),
		field.String("thumbnail").MaxLen(64).Optional().Nillable().Immutable(),
		field.Time("purged_at").Default(utcNow).Immutable().SchemaType(timestampType),
	}
}

func (PurgedVersion) Indexes() []ent.Index {
	return []ent.Index{index.Fields("purged_at")}
}
