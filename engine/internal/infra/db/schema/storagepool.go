package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// StoragePool is a group of storage backends for the files of some tenants. The default pool
// has no row: backends and tenants without a pool are in that one, and its strategy is in Cluster.
type StoragePool struct{ ent.Schema }

func (StoragePool) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (StoragePool) Fields() []ent.Field {
	return []ent.Field{
		field.String("name").MaxLen(nameLen).NotEmpty(),
		// See storage.Strategy.
		field.String("strategy").MaxLen(32).Default("round_robin"),
	}
}

func (StoragePool) Edges() []ent.Edge {
	return []ent.Edge{
		// A pool that is used can't be deleted. Its tenants would end up in the default one.
		edge.To("backends", StorageBackend.Type).Annotations(entsql.OnDelete(entsql.Restrict)),
		edge.To("tenants", TenantStorage.Type).Annotations(entsql.OnDelete(entsql.Restrict)),
	}
}

// TenantStorage says which pool the files of a tenant go to, and how far moving them there is.
// A tenant that never had another pool than the default one has no row.
type TenantStorage struct{ ent.Schema }

func (TenantStorage) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (TenantStorage) Fields() []ent.Field {
	return []ent.Field{
		field.String("tenant_id").MaxLen(idLen).SchemaType(idType).Unique().Immutable(),
		// NULL is the default pool.
		field.String("pool_id").MaxLen(idLen).SchemaType(idType).Optional().Nillable(),
		field.JSON("move", &StorageMove{}).Optional(),
		// These are as in StorageBackend.
		field.String("run_id").MaxLen(idLen).Optional().Nillable().SchemaType(idType),
		field.Time("running_until").Optional().Nillable().SchemaType(timestampType),
		field.Int("version").Default(0),
	}
}

func (TenantStorage) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("tenant", Tenant.Type).Ref("storage").Field("tenant_id").Unique().Required().Immutable(),
		edge.From("pool", StoragePool.Type).Ref("tenants").Field("pool_id").Unique(),
	}
}
