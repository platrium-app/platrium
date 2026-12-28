package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/field"
)

// Cluster describes the installation this database belongs to. It has exactly
// one row, written by the first engine that starts. Its ID is also in the
// key-value store, which shows that the two belong together.
type Cluster struct{ ent.Schema }

func (Cluster) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}} }

func (Cluster) Fields() []ent.Field {
	return []ent.Field{
		// Always 1. Being unique, it keeps a second row out.
		field.Int("slot").Unique().Immutable(),
		field.String("state").MaxLen(32),
		// While the state is "setting_up": when the engine that does it counts as
		// crashed, and another one takes over.
		field.Time("setup_until").Optional().Nillable().SchemaType(timestampType),
		field.String("deployment_type").MaxLen(32),
		// Tells whether an engine has the same PLATRIUM_SECRET_KEY as the first one.
		field.String("key_fingerprint").MaxLen(64).Immutable(),
		// Random, and part of every change feed token. A database that was restored from
		// a backup would hand out generations a second time. Clearing this makes the
		// next engine that starts choose another, and every client list again.
		field.String("feed_epoch").MaxLen(32).Optional().Nillable(),
		// Whether what several organizations upload is stored once for all of them. Otherwise
		// each has chunks of its own. It counts for uploads from now on: every version says
		// whose chunks it has. See fsops.ChunkOwner.
		field.Bool("shares_chunks").Default(false),
		// The strategy of the default storage pool, see StoragePool.
		field.String("storage_strategy").MaxLen(32).Default("round_robin"),
		field.Time("created_at").Default(utcNow).Immutable().SchemaType(timestampType),
	}
}

func (Cluster) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Table: "cluster", Checks: map[string]string{
			"cluster_slot": "slot = 1",
		}},
	}
}
