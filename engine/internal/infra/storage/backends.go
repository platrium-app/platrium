package storage

import (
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
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/storagebackend"
	"platrium/internal/infra/db/schema"
	"platrium/internal/infra/queue"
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
	// StateDisabled is one that an administrator turned off. It is never stored: what
	// is stored is whether it could be used.
	StateDisabled State = "DISABLED"
)

const (
	// lookEvery is how often a process looks at the table, should it have missed news.
	lookEvery = 30 * time.Second
	// checkEvery is how often one of the processes looks whether a backend can be reached.
	checkEvery = time.Minute
	// checkTimeout bounds that, and opening a backend.
	checkTimeout = 20 * time.Second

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

	// Changed is called after every change, to tell all processes and open pages.
	Changed func()
	// Request asks a worker to go on with setting a backend up.
	Request func(context.Context, ProvisionArgs) error

	lease, checkEvery time.Duration
	now               func() time.Time

	mu sync.Mutex
	// opened has what each open backend was opened with.
	opened map[string]string
	// said is why a backend couldn't be opened, so that the log has it once.
	said map[string]string
}

// NewBackends returns the backends in the database, which can be of these types.
func NewBackends(d *db.DB, m *Manager, keys *secrets.Keyring, types ...Type) *Backends {
	b := &Backends{
		db: d, manager: m, keys: keys, types: types,
		Changed: func() {}, Request: func(context.Context, ProvisionArgs) error { return nil },
		lease: provisionLease, checkEvery: checkEvery, now: time.Now,
		opened: map[string]string{}, said: map[string]string{},
	}
	m.Look = func(ctx context.Context) error { _, err := b.Look(ctx); return err }
	m.TestArrived = b.testArrived
	return b
}

// Types returns the types that a backend can have.
func (b *Backends) Types() []Type { return b.types }

func (b *Backends) typeOf(name string) (Type, bool) {
	i := slices.IndexFunc(b.types, func(t Type) bool { return t.Name == name })
	if i < 0 {
		// Another version of the engine added it.
		return Type{Name: name, Title: name, StoresNothing: true}, false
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
	// Problem is why it is unreachable.
	Problem string
	// Settings has the values that aren't secret, and SecretsSet the names of those
	// that are.
	Settings   map[string]string
	SecretsSet []string
	Enabled    bool
	ByHand     bool
	Steps      []StepStatus
	CreatedAt  time.Time
}

// StepStatus is how far a step is.
type StepStatus struct {
	Step
	State                         StepState
	Message                       string
	StartedAt, EndedAt, WaitUntil *time.Time
	// Instructions is what to do by hand, if it is time for that, and Entered what was
	// typed in the last time.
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
		Enabled: r.Enabled, ByHand: r.ByHand, CreatedAt: r.CreatedAt,
	}
	if ready(r) && !r.Enabled {
		s.State = StateDisabled
	}
	if State(r.State) == StateUnreachable {
		s.Problem = r.Problem
	}
	secret, err := b.openSecrets(r)
	if err != nil {
		return s, err
	}
	s.SecretsSet = slices.Sorted(maps.Keys(secret))
	for _, step := range t.Steps {
		at := stepOf(r, step.ID)
		view := StepStatus{
			Step: step, State: StepState(at.State), Message: at.Message,
			StartedAt: at.StartedAt, EndedAt: at.EndedAt, WaitUntil: at.WaitUntil, Entered: at.Entered,
		}
		if view.State == StepByHand && step.byHand != nil {
			on := On[map[string]string]{ID: r.ID, Settings: r.Settings, Results: results(r)}
			view.Instructions = step.byHand(on)
		}
		s.Steps = append(s.Steps, view)
	}
	return s, nil
}

// ready says whether a backend was set up.
func ready(r *ent.StorageBackend) bool {
	return State(r.State) == StateConnected || State(r.State) == StateUnreachable
}

func (b *Backends) openSecrets(r *ent.StorageBackend) (map[string]string, error) {
	out := map[string]string{}
	if r.Secrets == "" {
		return out, nil
	}
	plain, err := b.keys.Open(r.Secrets, r.ID)
	if err == nil {
		err = json.Unmarshal([]byte(plain), &out)
	}
	if err != nil {
		return nil, fmt.Errorf("the secrets of storage backend %q can't be read", r.ID)
	}
	return out, nil
}

func (b *Backends) seal(id string, secret map[string]string) (string, error) {
	if len(secret) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(secret)
	if err != nil {
		return "", err
	}
	return b.keys.Seal(string(raw), id)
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
	return On[map[string]string]{ID: r.ID, Settings: all, Results: results(r)}, nil
}

// Added is a backend to add.
type Added struct {
	Name, Type string
	Settings   map[string]string
	// ByHand says that somebody does what has to be done at the provider.
	ByHand bool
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
	if err := t.fits(a.Settings); err != nil {
		return "", err
	}
	id := nanoid.Must()
	shown, secret := t.split(a.Settings)
	sealed, err := b.seal(id, secret)
	if err != nil {
		return "", err
	}
	err = b.db.StorageBackend.Create().SetID(id).SetName(name).SetType(t.Name).SetSettings(shown).SetSecrets(sealed).
		SetByHand(a.ByHand).SetState(string(StateProvisioning)).Exec(ctx)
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
	return b.update(ctx, id, func(_ *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		u.SetName(name)
		return nil
	})
}

// takesFiles says whether new files can go to a backend.
func (b *Backends) takesFiles(r *ent.StorageBackend) bool {
	t, _ := b.typeOf(r.Type)
	return State(r.State) == StateConnected && r.Enabled && !t.StoresNothing
}

// SetEnabled turns a backend off or on again. The last one that new files can go to stays
// on.
func (b *Backends) SetEnabled(ctx context.Context, id string, enabled bool) error {
	return b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		if !ready(r) {
			return fmt.Errorf("%w: it isn't set up yet", apperr.ErrConflict)
		}
		if !enabled && b.takesFiles(r) {
			all, err := b.rows(ctx)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(all, func(o *ent.StorageBackend) bool { return o.ID != id && b.takesFiles(o) }) {
				return fmt.Errorf("%w: new files have nowhere else to go, so add other storage first", apperr.ErrConflict)
			}
		}
		u.SetEnabled(enabled)
		return nil
	})
}

// Remove removes a backend that holds nothing. What was made for it at the provider
// stays there.
func (b *Backends) Remove(ctx context.Context, id string) error {
	r, err := b.db.StorageBackend.Get(ctx, id)
	if ent.IsNotFound(err) {
		return notFound(id)
	}
	if err != nil {
		return err
	}
	switch {
	case ready(r) && r.Enabled:
		return fmt.Errorf("%w: disable it first", apperr.ErrConflict)
	case ready(r):
		holds, err := b.manager.chunkStore.AnyIn(ctx, id)
		if err != nil {
			return fmt.Errorf("failed to look for files in the storage backend: %w", err)
		}
		if holds {
			return fmt.Errorf("%w: there are still files in it", apperr.ErrConflict)
		}
	}
	n, err := b.db.StorageBackend.Delete().Where(storagebackend.ID(id), storagebackend.Version(r.Version)).Exec(ctx)
	if err != nil {
		return err
	}
	if n == 0 {
		return errChanged
	}
	b.Changed()
	if err := b.manager.queues.Unregister(ctx, queue.Owner{Kind: r.Type, ID: id}, eventsPurpose); err != nil {
		log.Printf("storage: %v", err)
	}
	if t, _ := b.typeOf(r.Type); t.removed != nil {
		on, err := b.on(r)
		if err == nil {
			err = t.removed(ctx, on)
		}
		if err != nil {
			log.Printf("storage: could not clean up after the backend %s: %s", id, clean(err, t, on.Settings))
		}
	}
	return nil
}

var errChanged = fmt.Errorf("%w: somebody else just changed it, try again", apperr.ErrConflict)

// update changes a backend, based on how it is right now. change may be called again.
func (b *Backends) update(ctx context.Context, id string, change func(*ent.StorageBackend, *ent.StorageBackendUpdate) error) error {
	for range 10 {
		r, err := b.db.StorageBackend.Get(ctx, id)
		if ent.IsNotFound(err) {
			return notFound(id)
		}
		if err != nil {
			return err
		}
		u := b.db.StorageBackend.Update().Where(storagebackend.ID(id), storagebackend.Version(r.Version)).AddVersion(1)
		if err := change(r, u); err != nil {
			return err
		}
		n, err := u.Save(ctx)
		if err != nil {
			return fmt.Errorf("failed to save the storage backend: %w", err)
		}
		if n > 0 {
			b.Changed()
			return nil
		}
	}
	return errChanged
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
	uploads := ""
	there := map[string]bool{}
	for _, r := range rows {
		there[r.ID] = true
		if uploads == "" && b.takesFiles(r) {
			uploads = r.ID // the oldest
		}
		next = min(next, b.unstick(ctx, r))
		b.open(ctx, r)
	}
	b.manager.UploadTo(uploads)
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
	if !ready(r) && (i < 0 || StepState(stepOf(r, t.Steps[i].ID).State) != StepWaiting) {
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
		b.say(r.ID, clean(err, t, on.Settings))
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
		if !known || !ready(r) {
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
		b.reached(ctx, r, clean(err, t, on.Settings))
	}
}

// reached saves whether a backend that was set up can be reached. problem is empty if so.
func (b *Backends) reached(ctx context.Context, r *ent.StorageBackend, problem string) {
	state := StateConnected
	if problem != "" {
		state = StateUnreachable
	}
	if State(r.State) == state && (problem == "" || r.Problem == problem) {
		return
	}
	log.Printf("storage: the backend %s is %s now. %s", r.ID, strings.ToLower(string(state)), problem)
	err := b.update(ctx, r.ID, func(now *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		if !ready(now) {
			return errors.New("it is being set up again")
		}
		u.SetState(string(state)).SetProblem(problem)
		return nil
	})
	if err != nil && ctx.Err() == nil {
		log.Printf("storage: %v", err)
	}
}

// clean returns the text of an error without any of the secrets, which a provider may
// have repeated.
func clean(err error, t Type, settings map[string]string) string {
	if err == nil {
		return ""
	}
	text := strings.ReplaceAll(strings.ToValidUTF8(err.Error(), "?"), "\x00", "?")
	_, secret := t.split(settings)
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
func stepOf(r *ent.StorageBackend, id string) schema.StorageStep {
	for _, s := range r.Steps {
		if s.ID == id {
			return s
		}
	}
	return schema.StorageStep{ID: id, State: string(StepPending)}
}

// withStep returns the steps with one of them changed.
func withStep(r *ent.StorageBackend, s schema.StorageStep) []schema.StorageStep {
	out := slices.Clone(r.Steps)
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
	return slices.IndexFunc(t.Steps, func(s Step) bool { return StepState(stepOf(r, s.ID).State) != StepDone })
}
