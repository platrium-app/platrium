package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// StorageBackend is somewhere that the bytes of files are kept, such as a disk or a
// bucket. Its ID is in the record of every chunk it has, so it never changes.
//
// Backends belong to the installation and not to a tenant.
type StorageBackend struct{ ent.Schema }

func (StorageBackend) Mixin() []ent.Mixin { return []ent.Mixin{IDMixin{}, TimeMixin{}} }

func (StorageBackend) Fields() []ent.Field {
	return []ent.Field{
		// Empty if nobody gave it one.
		field.String("name").MaxLen(nameLen).Default(""),
		// The kind of storage, which knows what the settings mean.
		field.String("type").MaxLen(32).NotEmpty().Immutable(),
		field.JSON("settings", map[string]string{}).Optional(),
		// The settings that are secret, as one JSON object that is sealed with
		// secrets.Keyring (enc:v1:...) and bound to the ID. Never the plaintext, never
		// returned by an API, never logged.
		field.Text("secrets").Optional().Sensitive(),
		field.String("state").MaxLen(32).NotEmpty(),
		// Why the backend is unreachable, or can't be removed.
		field.Text("problem").Optional(),
		// Turned off by an administrator: it gets no new files, and those in it still open.
		field.Bool("enabled").Default(true),
		// The StoragePool that it is in. NULL is the default pool.
		field.String("pool_id").MaxLen(idLen).SchemaType(idType).Optional().Nillable(),
		// What follows is about setting the backend up.

		// An administrator does what has to be done at the provider.
		field.Bool("by_hand").Default(false),
		field.JSON("steps", []StorageStep{}).Optional(),
		// The steps that undo the setup, once the backend is being removed.
		field.JSON("teardown", []StorageStep{}).Optional(),
		// The test objects that storage reported.
		field.JSON("arrived", []string{}).Optional(),
		// What a storage that reports over HTTP signs in with, the newest last.
		field.JSON("webhook_tokens", []WebhookToken{}).Optional().Sensitive(),
		// The run that is working on the steps, and when it counts as crashed.
		field.String("run_id").MaxLen(idLen).Optional().Nillable().SchemaType(idType),
		field.Time("running_until").Optional().Nillable().SchemaType(timestampType),

		// How far moving its files to another backend is.
		field.JSON("move", &StorageMove{}).Optional(),

		// Counts the changes, so that two that happen at once don't undo each other.
		field.Int("version").Default(0),
		// Until when something may still arrive in the storage that no server knows about,
		// because a client was given an upload URL. Empty if there never was one.
		field.Time("uploads_until").Optional().Nillable().SchemaType(timestampType),
		// When a worker or engine last looked whether the backend can be reached.
		field.Time("checked_at").Optional().Nillable().SchemaType(timestampType),
	}
}

func (StorageBackend) Edges() []ent.Edge {
	return []ent.Edge{edge.From("pool", StoragePool.Type).Ref("backends").Field("pool_id").Unique()}
}

// StorageMove is how far moving the files of a backend to another one is, or those of a tenant
// to another pool. A run goes through the chunks up to Cursor, about 100 at a time. There are
// several passes: later ones find what arrived meanwhile.
type StorageMove struct {
	// To is a backend, or a pool. An empty one is the default pool.
	To    string `json:"to"`
	State string `json:"state"`
	// Pass counts from 1. Passed is when it began.
	Pass   int       `json:"pass"`
	Passed time.Time `json:"passed"`
	Cursor string    `json:"cursor,omitempty"`
	// From is the backend that Cursor is in if there are several. Before the first one, the
	// pass goes through versions. Part counts the backends that it is through with, of Parts.
	From  string `json:"from,omitempty"`
	Part  int    `json:"part,omitempty"`
	Parts int    `json:"parts,omitempty"`
	// Until is when nothing can arrive any more in the backends that the files of a tenant
	// leave.
	Until *time.Time `json:"until,omitempty"`
	// At is the highest hash that this pass got to, which says how far it is.
	At string `json:"at,omitempty"`
	// Next is when the next run may start.
	Next time.Time `json:"next"`

	// Moved and Bytes are what was copied so far.
	Moved int   `json:"moved,omitempty"`
	Bytes int64 `json:"bytes,omitempty"`
	// Busy says that this pass copied something, or has to come back for something.
	Busy bool `json:"busy,omitempty"`
	// Bad has some of the chunks that this pass found missing or damaged, and Unreadable
	// those of the pass before.
	Bad        []string `json:"bad,omitempty"`
	Unreadable []string `json:"unreadable,omitempty"`

	// Problem is why the last run failed, and Failures how many did in a row.
	Problem  string `json:"problem,omitempty"`
	Failures int    `json:"failures,omitempty"`

	StartedAt time.Time  `json:"started_at"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
}

// WebhookToken is a token that a storage sends with what it reports. There are two while
// one replaces another.
type WebhookToken struct {
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"created_at"`
	// Used says that the storage has it.
	Used bool `json:"used,omitempty"`
}

// StorageStep is how far one step of setting a backend up, or of undoing that, is.
type StorageStep struct {
	ID    string `json:"id"`
	State string `json:"state"`
	// Message says why the step failed, or what it waits for.
	Message   string     `json:"message,omitempty"`
	StartedAt *time.Time `json:"started_at,omitempty"`
	EndedAt   *time.Time `json:"ended_at,omitempty"`
	// WaitUntil is when a step that waits has failed, and Otherwise what it says then.
	WaitUntil *time.Time `json:"wait_until,omitempty"`
	Otherwise string     `json:"otherwise,omitempty"`
	// Warnings is what the step found that isn't right, but didn't stop it.
	Warnings []string `json:"warnings,omitempty"`
	// Attempt counts how often a worker started the step. If it never did, there is nothing
	// to undo.
	Attempt int `json:"attempt,omitempty"`
	// Results is what later steps need to know, and Entered what an administrator typed.
	// Neither is ever secret.
	Results map[string]string `json:"results,omitempty"`
	Entered map[string]string `json:"entered,omitempty"`
}
