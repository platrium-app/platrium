package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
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
		field.String("name").MaxLen(nameLen).NotEmpty(),
		// The kind of storage, which knows what the settings mean.
		field.String("type").MaxLen(32).NotEmpty().Immutable(),
		field.JSON("settings", map[string]string{}).Optional(),
		// The settings that are secret, as one JSON object that is sealed with
		// secrets.Keyring (enc:v1:...) and bound to the ID. Never the plaintext, never
		// returned by an API, never logged.
		field.Text("secrets").Optional().Sensitive(),
		field.String("state").MaxLen(32).NotEmpty(),
		// Why the backend is unreachable.
		field.Text("problem").Optional(),
		// Turned off by an administrator: it gets no new files, and those in it still open.
		field.Bool("enabled").Default(true),
		// upload_slot is 1 for the backend that new files go to and NULL for all others,
		// like native_slot of a tenant. So there is never more than one.
		field.Int("upload_slot").Optional().Nillable().Unique(),
		// Whether new files ever went here. If not, there is nothing to look for before the
		// backend is removed.
		field.Bool("used").Default(false),

		// What follows is about setting the backend up.

		// An administrator does what has to be done at the provider.
		field.Bool("by_hand").Default(false),
		field.JSON("steps", []StorageStep{}).Optional(),
		// The test objects that storage reported.
		field.JSON("arrived", []string{}).Optional(),
		// The run that is working on the steps, and when it counts as crashed.
		field.String("run_id").MaxLen(idLen).Optional().Nillable().SchemaType(idType),
		field.Time("running_until").Optional().Nillable().SchemaType(timestampType),

		// Counts the changes, so that two that happen at once don't undo each other.
		field.Int("version").Default(0),
		// When a worker or engine last looked whether the backend can be reached.
		field.Time("checked_at").Optional().Nillable().SchemaType(timestampType),
	}
}

func (StorageBackend) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Checks: map[string]string{
			"storage_backend_upload_slot": "upload_slot IS NULL OR upload_slot = 1",
		}},
	}
}

// StorageStep is how far one step of setting a backend up is.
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
	// Attempt counts how often the step was started since the settings changed.
	Attempt int `json:"attempt,omitempty"`
	// Results is what later steps need to know, and Entered what an administrator typed.
	// Neither is ever secret.
	Results map[string]string `json:"results,omitempty"`
	Entered map[string]string `json:"entered,omitempty"`
}
