package storage

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/framework/form"
	"platrium/internal/fsops"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/storagebackend"
	"platrium/internal/infra/db/schema"
	"platrium/internal/secrets"
)

// State is how a backend is doing.
type State string

const (
	StateProvisioning       State = "PROVISIONING"
	StateProvisioningFailed State = "PROVISIONING_FAILED"
	StateConnected          State = "CONNECTED"
	// StateUnreachable is a backend that worked before and doesn't now.
	StateUnreachable State = "UNREACHABLE"
	// StateFull is a backend that had no room for a chunk. It stays that until an
	// administrator enables it again.
	StateFull State = "FULL"
	// StateDisabled is one that an administrator turned off. It is never stored: what
	// is stored is whether it could be used.
	StateDisabled State = "DISABLED"
	// StateDeprovisioning is one that is being removed.
	StateDeprovisioning       State = "DEPROVISIONING"
	StateDeprovisioningFailed State = "DEPROVISIONING_FAILED"
	// StateMigrating is one whose files are moving to another backend. Like StateDisabled, it
	// is never stored.
	StateMigrating State = "MIGRATING"
)

const (
	// lookEvery is how often a process looks at the table, should it have missed news.
	lookEvery = 30 * time.Second
	// checkEvery is how often one of the processes looks whether a backend can be reached.
	checkEvery = time.Minute
	// checkTimeout bounds that, and opening a backend.
	checkTimeout = 20 * time.Second
	// tryTimeout bounds what somebody waits for in the web app.
	tryTimeout = 45 * time.Second

	// uploadsMargin is added to the time that an upload URL works. The end of an upload
	// that began before may come later, and so may the news of it.
	uploadsMargin = time.Hour

	maxBackendName = 100
)

// Backends is the storage of the installation: the table that says which backends there
// are, and the way to change it. Every process with a Manager has one, and keeps the
// Manager in line with the table.
type Backends struct {
	db      *db.DB
	manager *Manager
	keys    *secrets.Keyring
	types   []Type

	// Manifests is needed to move the files of a tenant.
	Manifests *fsops.ManifestStore
	// AppURL is where storage reaches this server.
	AppURL string
	// Changed is called after every change, to tell all processes and open pages.
	Changed func()
	// Request asks a worker to go on with setting a backend up.
	Request func(context.Context, ProvisionArgs) error
	// RequestMove asks a worker to go on with moving the files of a backend.
	RequestMove func(context.Context, MoveArgs) error

	lease, checkEvery time.Duration
	now               func() time.Time

	mu sync.Mutex
	// opened has what each open backend was opened with.
	opened map[string]string
	// said is why a backend couldn't be opened, so that the log has it once.
	said map[string]string

	uploadsMu sync.Mutex
	// uploadsUntil is what this process last saved as uploads_until.
	uploadsUntil map[string]time.Time
}

// NewBackends returns the backends in the database, which can be of these types.
func NewBackends(d *db.DB, m *Manager, keys *secrets.Keyring, types ...Type) *Backends {
	b := &Backends{
		db: d, manager: m, keys: keys, types: types,
		Changed: func() {}, Request: func(context.Context, ProvisionArgs) error { return nil },
		RequestMove: func(context.Context, MoveArgs) error { return nil },
		lease:       provisionLease, checkEvery: checkEvery, now: time.Now,
		opened: map[string]string{}, said: map[string]string{}, uploadsUntil: map[string]time.Time{},
	}
	m.Look = func(ctx context.Context) error { _, err := b.Look(ctx); return err }
	m.TestArrived, m.Uploading, m.PoolOf, m.Full = b.testArrived, b.uploading, b.poolOfOwner, b.full
	return b
}

// Types returns the types that a backend can have.
func (b *Backends) Types() []Type { return b.types }

func (b *Backends) typeOf(name string) (Type, bool) {
	i := slices.IndexFunc(b.types, func(t Type) bool { return t.Name == name })
	if i < 0 {
		// Another version of the engine added it.
		return Type{About: About{Name: name, Title: name}}, false
	}
	return b.types[i], true
}

// firstBackend is the ID of the backend that an installation starts with. It is in the
// record of every chunk there.
const firstBackend = "default"

// EnsureFirst sets up storage in a folder of this server if there is no storage at all.
// If that fails, administrators see why, and can change the folder.
func (b *Backends) EnsureFirst(ctx context.Context, c Config) error {
	if any, err := b.db.StorageBackend.Query().Exist(ctx); err != nil || any {
		return err
	}
	folder, err := filepath.Abs(c.AttachedPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return fmt.Errorf("failed to make the folder for files: %w", err)
	}
	err = b.db.StorageBackend.Create().SetID(firstBackend).SetType(AttachedFSType).
		SetSettings(map[string]string{"mount_path": folder}).SetState(string(StateProvisioning)).Exec(ctx)
	if ent.IsConstraintError(err) {
		return nil // another engine was faster
	}
	if err != nil {
		return err
	}
	// Right here, so that files can be uploaded as soon as the server answers.
	return b.Provision(ctx, firstBackend)
}

// Status describes a backend, without its secrets.
type Status struct {
	ID string
	// Name is empty if nobody gave it one.
	Name  string
	Type  Type
	State State
	// Problem is why it is unreachable, or can't be removed.
	Problem string
	// Settings has the values that aren't secret, and SecretsSet the names of those
	// that are.
	Settings   map[string]string
	SecretsSet []string
	Enabled    bool
	ByHand     bool
	// Pool is the ID of the pool that it is in.
	Pool string
	// Webhook is nil if the storage doesn't report over HTTP.
	Webhook *WebhookStatus
	Steps   []StepStatus
	// Teardown is how far the removal is, if it began.
	Teardown []StepStatus
	// Leaves names what we made and didn't undo yet, and Stays what we never touch.
	Leaves, Stays []string
	// Move is nil if its files never moved anywhere.
	Move      *MoveStatus
	CreatedAt time.Time
}

// StepStatus is how far a step is.
type StepStatus struct {
	Step
	State                         StepState
	Message                       string
	StartedAt, EndedAt, WaitUntil *time.Time
	// Instructions is what to do by hand, if it is time for that. Those of a webhook stay,
	// because its token can be replaced. Entered is what was typed in the last time.
	Instructions []Instruction
	Entered      map[string]string
}

// List returns every backend, the oldest first.
func (b *Backends) List(ctx context.Context) ([]Status, error) {
	rows, err := b.rows(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Status, len(rows))
	for i, r := range rows {
		if out[i], err = b.status(r); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (b *Backends) rows(ctx context.Context) ([]*ent.StorageBackend, error) {
	rows, err := b.db.StorageBackend.Query().Order(storagebackend.ByCreatedAt(), storagebackend.ByID()).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to read the storage backends: %w", err)
	}
	return rows, nil
}

// Get returns one backend.
func (b *Backends) Get(ctx context.Context, id string) (Status, error) {
	r, err := b.db.StorageBackend.Get(ctx, id)
	if ent.IsNotFound(err) {
		return Status{}, notFound(id)
	}
	if err != nil {
		return Status{}, err
	}
	return b.status(r)
}

func notFound(id string) error { return fmt.Errorf("%w: storage backend %q", apperr.ErrNotFound, id) }

func (b *Backends) status(r *ent.StorageBackend) (Status, error) {
	t, _ := b.typeOf(r.Type)
	s := Status{
		ID: r.ID, Name: r.Name, Type: t, State: State(r.State), Settings: r.Settings,
		Enabled: r.Enabled, ByHand: r.ByHand, CreatedAt: r.CreatedAt, Pool: cmp.Or(poolOf(r), DefaultPool),
	}
	if ready(r) && !r.Enabled {
		s.State = StateDisabled
	}
	s.Move = moveStatus(rowOf(r))
	if s.Move != nil && s.Move.State == MoveRunning && ready(r) && State(r.State) != StateUnreachable {
		s.State = StateMigrating
	}
	if State(r.State) == StateUnreachable || State(r.State) == StateDeprovisioningFailed {
		s.Problem = r.Problem
	}
	secret, err := b.openSecrets(r)
	if err != nil {
		return s, err
	}
	s.SecretsSet = slices.Sorted(maps.Keys(secret))
	// Without the secrets, because all that comes from it is shown.
	on := On[map[string]string]{ID: r.ID, Settings: r.Settings, Results: results(r), ByHand: r.ByHand}
	if t.reported != nil {
		s.Webhook = b.webhook(r)
	}
	for _, step := range t.Steps {
		at := stepOf(r.Steps, step.ID)
		view := viewOf(step, at)
		if step.byHand != nil && (view.State == StepByHand || step.Webhook && view.State == StepDone) {
			view.Instructions = step.byHand(on)
		}
		s.Steps = append(s.Steps, view)
	}
	for _, u := range toUndo(t, r) {
		at := stepOf(r.Teardown, u.ID)
		if len(r.Teardown) > 0 {
			s.Teardown = append(s.Teardown, viewOf(Step{ID: u.ID, Title: u.Title}, at))
		}
		if StepState(at.State) != StepDone {
			s.Leaves = append(s.Leaves, u.leaves(on))
		}
	}
	if t.stays != nil {
		s.Stays = t.stays(on)
	}
	return s, nil
}

func viewOf(step Step, at schema.StorageStep) StepStatus {
	step.Warnings = slices.Concat(at.Warnings, step.Warnings)
	return StepStatus{
		Step: step, State: StepState(at.State), Message: at.Message,
		StartedAt: at.StartedAt, EndedAt: at.EndedAt, WaitUntil: at.WaitUntil, Entered: at.Entered,
	}
}

// ready says whether a backend was set up.
func ready(r *ent.StorageBackend) bool {
	return slices.Contains([]State{StateConnected, StateFull, StateUnreachable}, State(r.State))
}

func (b *Backends) openSecrets(r *ent.StorageBackend) (map[string]string, error) {
	out, err := b.keys.OpenValues(r.Secrets, r.ID)
	if err != nil {
		return nil, fmt.Errorf("the secrets of storage backend %q can't be read", r.ID)
	}
	return out, nil
}

// on returns what a type gets to work with, which includes the secrets.
func (b *Backends) on(r *ent.StorageBackend) (On[map[string]string], error) {
	secret, err := b.openSecrets(r)
	if err != nil {
		return On[map[string]string]{}, err
	}
	all := maps.Clone(r.Settings)
	if all == nil {
		all = map[string]string{}
	}
	maps.Copy(all, secret)
	return On[map[string]string]{ID: r.ID, Settings: all, Results: results(r), ByHand: r.ByHand}, nil
}

// Added is a backend to add.
type Added struct {
	Name, Type string
	Settings   map[string]string
	// ByHand says that somebody does what has to be done at the provider.
	ByHand bool
	// Pool is the ID of a pool. Empty is the default one.
	Pool string
}

// Add adds a backend, starts to set it up, and returns its ID.
func (b *Backends) Add(ctx context.Context, a Added) (string, error) {
	name, err := checkName(a.Name)
	if err != nil {
		return "", err
	}
	t, known := b.typeOf(a.Type)
	switch {
	case !known:
		return "", fmt.Errorf("%w: there is no storage type %q to add", apperr.ErrInvalid, a.Type)
	case a.ByHand && !t.ByHand():
		return "", fmt.Errorf("%w: nothing has to be done by hand for this type", apperr.ErrInvalid)
	}
	if err := form.Check(t.Fields, a.Settings); err != nil {
		return "", err
	}
	pool, err := b.poolID(ctx, a.Pool)
	if err != nil {
		return "", err
	}
	id := nanoid.Must()
	shown, secret := form.Split(t.Fields, a.Settings)
	sealed, err := b.keys.SealValues(secret, id)
	if err != nil {
		return "", err
	}
	details := audit.Details{"type": t.Name}
	maps.Copy(details, shown)
	err = b.db.WithTx(ctx, func(tx *ent.Tx) error {
		audit.InTx(ctx, tx, audit.Event{
			Action: audit.StorageAdded, TenantID: audit.Native, Item: audit.Party{Type: "storage_backend", ID: id, Name: name}, Details: details,
		})
		return tx.StorageBackend.Create().SetID(id).SetName(name).SetType(t.Name).SetSettings(shown).SetSecrets(sealed).
			SetByHand(a.ByHand).SetNillablePoolID(pool).SetState(string(StateProvisioning)).Exec(ctx)
	})
	if err != nil {
		return "", fmt.Errorf("failed to save the storage backend: %w", err)
	}
	b.Changed()
	b.request(ctx, id)
	return id, nil
}

func checkName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > maxBackendName || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("%w: the name can have up to %d characters", apperr.ErrInvalid, maxBackendName)
	}
	return name, nil
}

// Rename changes the name.
func (b *Backends) Rename(ctx context.Context, id, name string) error {
	name, err := checkName(name)
	if err != nil {
		return err
	}
	var e audit.Event
	return b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		if name != r.Name {
			e = event(audit.StorageRenamed, r)
			e.Details.Change("name", r.Name, name)
		}
		u.SetName(name)
		return nil
	}, &e)
}

// takesFiles says whether new files can go to a backend.
func (b *Backends) takesFiles(r *ent.StorageBackend) bool {
	_, known := b.typeOf(r.Type)
	return State(r.State) == StateConnected && r.Enabled && known
}

// SetEnabled turns a backend off or on again. The last one that new files can go to stays
// on. Turning on one that was full has new files go to it again.
func (b *Backends) SetEnabled(ctx context.Context, id string, enabled bool) error {
	all, err := b.rows(ctx)
	if err != nil {
		return err
	}
	tenants, err := b.tenantRows(ctx)
	if err != nil {
		return err
	}
	var e audit.Event
	return b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		if !ready(r) {
			return fmt.Errorf("%w: it isn't set up yet", apperr.ErrConflict)
		}
		if enabled && moving(r.Move) {
			return fmt.Errorf("%w: its files are being moved. Stop that first", apperr.ErrConflict)
		}
		if !enabled && b.takesFiles(r) {
			if movesTo(all, id) {
				return fmt.Errorf("%w: files are being moved to it. Stop that first", apperr.ErrConflict)
			}
			pool := poolOf(r)
			needed := pool == "" || slices.ContainsFunc(tenants, func(t *ent.TenantStorage) bool { return poolOfTenant(t) == pool })
			if needed && !slices.ContainsFunc(all, func(o *ent.StorageBackend) bool { return o.ID != id && poolOf(o) == pool && b.takesFiles(o) }) {
				return fmt.Errorf("%w: new files have nowhere else to go, so add other storage first", apperr.ErrConflict)
			}
		}
		if enabled {
			e = event(audit.StorageEnabled, r)
			if State(r.State) == StateFull {
				u.SetState(string(StateConnected))
			}
		} else {
			e = event(audit.StorageDisabled, r)
		}
		u.SetEnabled(enabled)
		return nil
	}, &e)
}

// ChangeKeys replaces the keys of a backend that was set up, if the new ones work. Its
// queue may have keys too, which stay what they are.
func (b *Backends) ChangeKeys(ctx context.Context, id string, keys map[string]string) error {
	r, err := b.db.StorageBackend.Get(ctx, id)
	if ent.IsNotFound(err) {
		return notFound(id)
	}
	if err != nil {
		return err
	}
	t, _ := b.typeOf(r.Type)
	switch {
	case t.tryKeys == nil:
		return fmt.Errorf("%w: storage of this type has no keys", apperr.ErrConflict)
	case !ready(r) && State(r.State) != StateDeprovisioningFailed:
		return fmt.Errorf("%w: the keys can only be changed once it is set up", apperr.ErrConflict)
	}
	on, err := b.on(r)
	if err != nil {
		return err
	}
	if on.Settings, err = form.ReplaceKeys(t.Fields, on.Settings, keys); err != nil {
		return err
	}
	trying, cancel := context.WithTimeout(ctx, tryTimeout)
	defer cancel()
	if err := t.tryKeys(trying, on); err != nil {
		return fmt.Errorf("%w: these keys don't work: %s", apperr.ErrInvalid, clean(err, secretsIn(t.Fields, on.Settings)))
	}
	shown, secret := form.Split(t.Fields, on.Settings)
	sealed, err := b.keys.SealValues(secret, id)
	if err != nil {
		return err
	}
	var e audit.Event
	return b.update(ctx, id, func(now *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		if now.Secrets != r.Secrets || !maps.Equal(now.Settings, r.Settings) || !ready(now) && State(now.State) != StateDeprovisioningFailed {
			return errChanged
		}
		e = event(audit.StorageKeysChanged, now)
		changes(e.Details, t.Fields, now.Settings, shown, keys)
		u.SetSettings(shown).SetSecrets(sealed).ClearCheckedAt() // so that it is checked right away
		return nil
	}, &e)
}

// uploading notes that upload URLs of a backend are about to be given out. It saves that
// rarely, and always for longer than such a URL works.
func (b *Backends) uploading(ctx context.Context, id string) error {
	b.uploadsMu.Lock()
	defer b.uploadsMu.Unlock()
	now := b.now().UTC()
	if until, known := b.uploadsUntil[id]; known && (until.IsZero() || until.After(now)) {
		return nil
	}
	r, err := b.db.StorageBackend.Get(ctx, id)
	if err != nil {
		return err
	}
	t, _ := b.typeOf(r.Type)
	if t.UploadsLast == 0 {
		b.uploadsUntil[id] = time.Time{}
		return nil
	}
	// One hour from now this is saved again, and until then it is long enough.
	saved := now.Add(t.UploadsLast + uploadsMargin + time.Hour)
	n, err := b.db.StorageBackend.Update().
		Where(storagebackend.ID(id), storagebackend.StateIn(string(StateConnected), string(StateFull), string(StateUnreachable)),
			storagebackend.Or(storagebackend.UploadsUntilIsNil(), storagebackend.UploadsUntilLT(saved))).
		SetUploadsUntil(saved).AddVersion(1).Save(ctx)
	if err != nil {
		return err
	}
	if n == 0 && (r.UploadsUntil == nil || r.UploadsUntil.Before(now.Add(t.UploadsLast))) {
		return fmt.Errorf("storage backend %q takes no files any more", id)
	}
	b.uploadsUntil[id] = now.Add(time.Hour)
	return nil
}

var errChanged = fmt.Errorf("%w: somebody else just changed it, try again", apperr.ErrConflict)

// update changes a backend, based on how it is right now. change may be called again, and must
// not use the database. If it sets one of the events, the audit log gets that with the change.
func (b *Backends) update(ctx context.Context, id string, change func(*ent.StorageBackend, *ent.StorageBackendUpdate) error, events ...*audit.Event) error {
	for range 10 {
		n := 0
		err := b.db.WithTx(ctx, func(tx *ent.Tx) error {
			r, err := tx.StorageBackend.Get(ctx, id)
			if ent.IsNotFound(err) {
				return notFound(id)
			}
			if err != nil {
				return err
			}
			for _, e := range events {
				*e = audit.Event{}
			}
			u := tx.StorageBackend.Update().Where(storagebackend.ID(id), storagebackend.Version(r.Version)).AddVersion(1)
			if err := change(r, u); err != nil {
				return err
			}
			if n, err = u.Save(ctx); err != nil {
				return fmt.Errorf("failed to save the storage backend: %w", err)
			}
			for _, e := range events {
				if n > 0 && e.Action != "" {
					audit.InTx(ctx, tx, *e)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if n > 0 {
			b.Changed()
			return nil
		}
	}
	return errChanged
}

// event is something that was done with a backend. Storage belongs to whoever runs the server.
func event(action audit.Action, r *ent.StorageBackend) audit.Event {
	return audit.Event{
		Action: action, TenantID: audit.Native, Item: audit.Party{Type: "storage_backend", ID: r.ID, Name: r.Name}, Details: audit.Details{},
	}
}

// changes adds which settings changed, and which secrets were typed, but not what they are.
func changes(d audit.Details, fields []form.Field, before, after, typed map[string]string) {
	for _, f := range fields {
		if f.Kind != form.Secret {
			d.Change(f.Name, before[f.Name], after[f.Name])
		} else if typed[f.Name] != "" {
			d[f.Name] = "set"
		}
	}
}

// Start opens the backends and keeps up with the table until ctx ends. changed receives
// whenever any process called Changed.
func (b *Backends) Start(ctx context.Context, changed <-chan struct{}) error {
	next, err := b.Look(ctx)
	if err != nil {
		return err
	}
	go func() {
		b.Check(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-changed:
			case <-time.After(next):
			}
			if next, err = b.Look(ctx); err != nil {
				next = lookEvery
				if ctx.Err() == nil {
					log.Printf("storage: could not look at the backends, trying again soon: %v", err)
				}
			}
			b.Check(ctx)
		}
	}()
	return nil
}

// Look opens, reopens and forgets backends, so that they match the table, and takes care
// of those whose setup got stuck. It returns when it should be called again at the
// latest.
func (b *Backends) Look(ctx context.Context) (next time.Duration, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rows, err := b.rows(ctx)
	if err != nil {
		return 0, err
	}
	next = lookEvery
	uploads, err := b.uploadsTo(ctx, rows)
	if err != nil {
		return 0, err
	}
	there := map[string]bool{}
	for _, r := range rows {
		there[r.ID] = true
		next = min(next, b.unstick(ctx, r))
		b.open(ctx, r)
	}
	b.manager.UploadTo(uploads)
	tenants, err := b.tenantRows(ctx)
	if err != nil {
		return 0, err
	}
	for _, t := range tenants {
		next = min(next, b.unstickMove(ctx, tenantRow(t)))
	}
	for id := range b.opened {
		if !there[id] {
			delete(b.opened, id)
			b.manager.StopBackend(id)
		}
	}
	return next, nil
}

// open opens a backend that is ready, or that waits for a test object: what storage
// reports can only be read by a backend that is open.
func (b *Backends) open(ctx context.Context, r *ent.StorageBackend) {
	t, known := b.typeOf(r.Type)
	if !known {
		b.say(r.ID, "this version of the engine doesn't know its type "+r.Type)
		return
	}
	i := current(t, r)
	waits := State(r.State) == StateProvisioning && i >= 0 && StepState(stepOf(r.Steps, t.Steps[i].ID).State) == StepWaiting
	if !ready(r) && !waits {
		return
	}
	on, err := b.on(r)
	if err != nil {
		b.say(r.ID, err.Error())
		return
	}
	// The sealed secrets are another text whenever they were saved.
	with, err := json.Marshal([]any{r.Settings, r.Secrets, on.Results})
	if err != nil || b.opened[r.ID] == string(with) {
		return
	}
	opening, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	backend, err := t.open(opening, on)
	if err == nil {
		err = b.manager.StartBackend(opening, r.Type, r.ID, backend)
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		b.say(r.ID, clean(err, secretsIn(t.Fields, on.Settings)))
		return
	}
	b.opened[r.ID] = string(with)
	delete(b.said, r.ID)
}

func (b *Backends) say(id, problem string) {
	if b.said[id] != problem {
		b.said[id] = problem
		log.Printf("storage: the backend %s can't be used: %s", id, problem)
	}
}

// Check looks whether the backends can be reached. For each of them, one process does
// that at a time.
func (b *Backends) Check(ctx context.Context) {
	rows, err := b.rows(ctx)
	if err != nil {
		return // Look said so already
	}
	for _, r := range rows {
		t, known := b.typeOf(r.Type)
		if !known || !ready(r) || State(r.State) == StateFull { // that one waits for an administrator
			continue
		}
		now := b.now().UTC()
		n, err := b.db.StorageBackend.Update().
			Where(storagebackend.ID(r.ID), storagebackend.Or(storagebackend.CheckedAtIsNil(), storagebackend.CheckedAtLTE(now.Add(-b.checkEvery)))).
			SetCheckedAt(now).Save(ctx)
		if err != nil || n == 0 {
			continue
		}
		on, err := b.on(r)
		if err == nil {
			checking, cancel := context.WithTimeout(ctx, checkTimeout)
			err = t.check(checking, on)
			cancel()
		}
		if ctx.Err() != nil {
			return
		}
		state, problem := StateConnected, ""
		if err != nil {
			state, problem = StateUnreachable, clean(err, secretsIn(t.Fields, on.Settings))
		}
		b.reached(ctx, r, state, problem)
	}
}

// reached saves how a backend that was set up is doing. problem is why it can't be reached.
func (b *Backends) reached(ctx context.Context, r *ent.StorageBackend, state State, problem string) {
	if State(r.State) == state && (problem == "" || r.Problem == problem) {
		return
	}
	log.Printf("storage: the backend %s is %s now. %s", r.ID, strings.ToLower(string(state)), problem)
	err := b.update(ctx, r.ID, func(now *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		if !ready(now) {
			return errors.New("it is being removed")
		}
		if State(now.State) == StateFull {
			return errStillFull
		}
		u.SetState(string(state)).SetProblem(problem)
		return nil
	})
	if err != nil && ctx.Err() == nil && !errors.Is(err, errStillFull) {
		log.Printf("storage: %v", err)
	}
}

var errStillFull = errors.New("it is marked as full already")

// full has no more new files go to a backend, since one had no room there.
func (b *Backends) full(ctx context.Context, id string) {
	// Whoever sent the chunk may be gone.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkTimeout)
	defer cancel()
	err := b.update(ctx, id, func(now *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		if State(now.State) == StateFull {
			return errStillFull
		}
		if !ready(now) {
			return errors.New("it is being removed")
		}
		u.SetState(string(StateFull)).SetProblem("")
		return nil
	})
	if err == nil {
		log.Printf("storage: the backend %s is full now", id)
	} else if !errors.Is(err, errStillFull) {
		log.Printf("storage: the backend %s is full, but that could not be saved: %v", id, err)
	}
}

// clean returns the text of an error without any of the secrets, which a provider may
// have repeated.
func clean(err error, secret []string) string {
	if err == nil {
		return ""
	}
	text := strings.ReplaceAll(strings.ToValidUTF8(err.Error(), "?"), "\x00", "?")
	for _, value := range secret {
		for _, spelled := range []string{value, url.QueryEscape(value), url.PathEscape(value)} {
			text = strings.ReplaceAll(text, spelled, "•••")
		}
	}
	if r := []rune(text); len(r) > maxMessage {
		text = string(r[:maxMessage]) + "…"
	}
	return text
}

const maxMessage = 1000

// stepOf returns how far a step is. One that isn't saved yet has not started.
func stepOf(steps []schema.StorageStep, id string) schema.StorageStep {
	for _, s := range steps {
		if s.ID == id {
			return s
		}
	}
	return schema.StorageStep{ID: id, State: string(StepPending)}
}

// withStep returns the steps with one of them changed.
func withStep(steps []schema.StorageStep, s schema.StorageStep) []schema.StorageStep {
	out := slices.Clone(steps)
	for i := range out {
		if out[i].ID == s.ID {
			out[i] = s
			return out
		}
	}
	return append(out, s)
}

// results is what all steps produced.
func results(r *ent.StorageBackend) map[string]string {
	out := map[string]string{}
	for _, s := range r.Steps {
		maps.Copy(out, s.Results)
	}
	return out
}

// current is the first step that isn't done, or -1.
func current(t Type, r *ent.StorageBackend) int {
	return slices.IndexFunc(t.Steps, func(s Step) bool { return StepState(stepOf(r.Steps, s.ID).State) != StepDone })
}
