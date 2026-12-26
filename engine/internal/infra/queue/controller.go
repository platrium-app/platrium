package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"platrium/internal/apperr"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	entqueue "platrium/internal/infra/db/ent/queue"
	"platrium/internal/infra/driver"
	"platrium/internal/infra/form"
	"platrium/internal/secrets"
)

// Names are made of these. A queue service allows about 80 characters, and the name
// of the installation takes 31 of them.
var (
	validKind    = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	validID      = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	validPurpose = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

const maxName = 48

// Backends is where queues can be.
type Backends struct {
	// Own names the driver that the queues of this server go to.
	Own string
	// Clustered says that several processes work on these queues. Each of them has to
	// see the same, so drivers that can't be shared are refused.
	Clustered bool
	Drivers   map[string]driver.Driver[Broker]
}

// Owner is whoever has a queue: what kind of thing that is, such as "s3" or "job_group",
// and which one.
type Owner struct{ Kind, ID string }

func (o Owner) String() string { return o.Kind + " " + o.ID }

// Registration describes a queue. Its owner and its purpose say which one it is.
type Registration struct {
	Owner Owner
	// Purpose is what the queue is for, such as "storage_events". An owner has one
	// queue for each.
	Purpose string
	// External says that somebody else made the queue, so this server only reads it. It
	// needs a Driver and Attributes.
	//
	// A queue of ours gets both from the Controller, unless it has to be somewhere else
	// than the rest, such as next to the bucket whose events go there. Then it names a
	// Driver that is Keyed, and with Attributes says where.
	External   bool
	Driver     string
	Attributes Attributes
	// Keys opens a queue that isn't in our own account. Nil means the settings of the
	// driver. They are only needed to register the queue, and nobody gets them back.
	Keys map[string]string
	// JobGroup is the group whose jobs handle the messages, or empty if none does.
	JobGroup string

	// sealed is Keys as it is in the database.
	sealed string
}

// OwnKeys says whether a registered queue has keys of its own.
func (r Registration) OwnKeys() bool { return r.sealed != "" }

// Name is what the queue is called. Nobody can choose another one, and the
// Controller refuses one that somebody else has.
func (r Registration) Name() string { return r.Owner.Kind + "_" + r.Owner.ID + "_" + r.Purpose }

// Equal says whether two registrations are the same in everything.
func (r Registration) Equal(other Registration) bool {
	return r.Owner == other.Owner && r.Purpose == other.Purpose && r.External == other.External &&
		r.Driver == other.Driver && r.JobGroup == other.JobGroup && maps.Equal(r.Attributes, other.Attributes) &&
		maps.Equal(r.Keys, other.Keys) && r.sealed == other.sealed
}

// Registered is a queue that exists. Its Driver is always set.
type Registered struct {
	ID        string
	CreatedAt time.Time
	Registration
}

// Controller owns all queues: it creates and registers them, and publishes to
// them. Whoever needs a queue asks it, and workers read what is registered.
//
// It knows nothing about jobs or storage. A queue gives each message to one reader,
// so it is no way to tell every engine something.
type Controller struct {
	db       *db.DB
	keys     *secrets.Keyring
	prefix   string
	backends Backends

	mu sync.Mutex
	// brokers has one for each driver, and for each account that queues have.
	brokers map[driver.Driver[Broker]]*lazyBroker
	// known has the queues of ours that this process registered, by name, without what
	// the driver says about them.
	known map[string]Registration
	// changed is closed, and replaced, when this process registers or removes one.
	changed chan struct{}
}

// lazyBroker is a driver that is opened when a queue needs it. One that can't be
// opened now may work later.
type lazyBroker struct {
	driver driver.Driver[Broker]
	mu     sync.Mutex
	broker Broker
}

func (l *lazyBroker) open(ctx context.Context) (Broker, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.broker != nil {
		return l.broker, nil
	}
	if problems := l.driver.Check(); len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, " "))
	}
	b, err := l.driver.Open(ctx)
	if err == nil {
		l.broker = b
	}
	return b, err
}

// NewController returns the controller of an installation. It opens the driver for
// our own queues, and forgets those that ended with an earlier process.
func NewController(ctx context.Context, d *db.DB, keys *secrets.Keyring, clusterID string, b Backends) (*Controller, error) {
	c := &Controller{
		db: d, keys: keys, prefix: "platrium-" + clusterID + "-", backends: b, brokers: map[driver.Driver[Broker]]*lazyBroker{},
		known: map[string]Registration{}, changed: make(chan struct{}),
	}
	if err := c.usable(b.Own); err != nil {
		return nil, err
	}
	if _, err := c.broker(ctx, Registration{Driver: b.Own}); err != nil {
		return nil, err
	}
	// They held nothing any more, and whoever still needs one registers it again.
	for name, drv := range b.Drivers {
		if drv.Shareable() {
			continue
		}
		if _, err := d.Queue.Delete().Where(entqueue.Driver(name), entqueue.External(false)).Exec(ctx); err != nil {
			return nil, fmt.Errorf("failed to remove the old %s queues: %w", name, err)
		}
	}
	return c, nil
}

// usable says whether queues may be registered with a driver.
func (c *Controller) usable(name string) error {
	drv, ok := c.backends.Drivers[name]
	switch {
	case !ok:
		return fmt.Errorf("unknown queue driver: %q", name)
	case c.backends.Clustered && !drv.Shareable():
		return fmt.Errorf("%s queues can't be shared between processes, which a cluster needs", name)
	}
	return nil
}

// broker returns the one that a queue is in.
func (c *Controller) broker(ctx context.Context, r Registration) (Broker, error) {
	drv, ok := c.backends.Drivers[r.Driver]
	if !ok {
		return nil, fmt.Errorf("unknown queue driver: %q", r.Driver)
	}
	if keyed, ok := drv.(Keyed); ok {
		keys, err := c.openKeys(r)
		if err != nil {
			return nil, err
		}
		drv = keyed.For(r.Attributes, keys)
	}
	c.mu.Lock()
	l := c.brokers[drv]
	if l == nil {
		l = &lazyBroker{driver: drv}
		c.brokers[drv] = l
	}
	c.mu.Unlock()
	b, err := l.open(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to open the %s queues: %w", r.Driver, err)
	}
	return b, nil
}

// boundTo is what the sealed keys of a queue are bound to.
func (r Registration) boundTo() string { return "queue " + r.Driver + " " + r.Name() }

func (c *Controller) openKeys(r Registration) (map[string]string, error) {
	if r.sealed == "" {
		return r.Keys, nil
	}
	var keys map[string]string
	plain, err := c.keys.Open(r.sealed, r.boundTo())
	if err == nil {
		err = json.Unmarshal([]byte(plain), &keys)
	}
	if err != nil {
		return nil, fmt.Errorf("the keys of the queue %s can't be read", r.Name())
	}
	return keys, nil
}

func (c *Controller) sealKeys(r Registration) (string, error) {
	if len(r.Keys) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(r.Keys)
	if err != nil {
		return "", err
	}
	return c.keys.Seal(string(raw), r.boundTo())
}

// Register makes sure that a queue exists, and that workers read it. It may be
// called any number of times. Registered again with other values, a queue gets those.
// If its name belongs to somebody else, it returns apperr.ErrConflict.
func (c *Controller) Register(ctx context.Context, r Registration) error {
	r, err := c.complete(r)
	if err != nil {
		return err
	}
	// The queue comes first, so that every registered one can be used.
	_, attributes, err := c.open(ctx, r)
	if err != nil {
		return err
	}
	asked := r
	r.Attributes = attributes
	changed, err := c.save(ctx, r)
	if err != nil {
		return fmt.Errorf("failed to register the queue %s: %w", r.Name(), err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.routine(asked) {
		c.known[r.Name()] = asked
	}
	if changed {
		c.wake()
	}
	return nil
}

// routine says whether a queue is one of those that whoever needs it registers over and
// over: in our own account, without anything special.
func (c *Controller) routine(r Registration) bool {
	return !r.External && r.Driver == c.backends.Own && r.Attributes == nil && r.Keys == nil
}

// complete checks a registration and fills in our own driver.
func (c *Controller) complete(r Registration) (Registration, error) {
	if !validKind.MatchString(r.Owner.Kind) || !validID.MatchString(r.Owner.ID) || !validPurpose.MatchString(r.Purpose) || len(r.Name()) > maxName {
		return r, fmt.Errorf("%q can't be the name of a queue: the owner and the purpose may only have letters, digits and underscores, %d in all", r.Name(), maxName)
	}
	if r.Driver == "" && !r.External && r.Attributes == nil && r.Keys == nil {
		r.Driver = c.backends.Own
	}
	keyed, ok := c.backends.Drivers[r.Driver].(Keyed)
	if !ok && (r.Keys != nil || !r.External && !c.routine(r)) {
		return r, fmt.Errorf("the queue %s is ours, so its driver, attributes and keys can't be chosen", r.Name())
	}
	if r.Keys != nil {
		if err := form.Check(keyed.KeyFields(), r.Keys); err != nil {
			return r, err
		}
	}
	return r, c.usable(r.Driver)
}

// save writes the row of a queue, and says whether that changed anything.
func (c *Controller) save(ctx context.Context, r Registration) (changed bool, err error) {
	sealed, err := c.sealKeys(r)
	if err != nil {
		return false, err
	}
	for range 5 {
		row, err := c.db.Queue.Query().Where(entqueue.Name(r.Name()), entqueue.Driver(r.Driver)).Only(ctx)
		if ent.IsNotFound(err) {
			err = c.db.Queue.Create().SetName(r.Name()).SetDriver(r.Driver).
				SetOwnerKind(r.Owner.Kind).SetOwnerID(r.Owner.ID).SetPurpose(r.Purpose).
				SetExternal(r.External).SetAttributes(r.Attributes).SetSecrets(sealed).SetJobGroup(r.JobGroup).Exec(ctx)
			if !ent.IsConstraintError(err) {
				return true, err
			}
			continue // somebody else was faster
		}
		if err != nil {
			return false, err
		}
		have := registered(row).Registration
		if have.Owner != r.Owner || have.Purpose != r.Purpose {
			return false, fmt.Errorf("%w: it is the %s queue of %s", apperr.ErrConflict, have.Purpose, have.Owner)
		}
		// Sealed again, the same keys are another text. If they can't be read, they are
		// replaced.
		if keys, err := c.openKeys(have); err == nil {
			have.Keys, have.sealed = keys, ""
		}
		if have.Equal(r) {
			return false, nil
		}
		err = c.db.Queue.UpdateOne(row).SetExternal(r.External).SetAttributes(r.Attributes).SetSecrets(sealed).SetJobGroup(r.JobGroup).Exec(ctx)
		if !ent.IsNotFound(err) {
			return true, err
		}
	}
	return false, errors.New("it kept changing")
}

// Unregister makes workers stop reading a queue. What they are working on is
// finished. The queue stays, with everything in it.
func (c *Controller) Unregister(ctx context.Context, owner Owner, purpose string) error {
	name := Registration{Owner: owner, Purpose: purpose}.Name()
	_, err := c.db.Queue.Delete().
		Where(entqueue.Name(name), entqueue.OwnerKind(owner.Kind), entqueue.OwnerID(owner.ID), entqueue.Purpose(purpose)).Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to unregister the queue %s: %w", name, err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known[name].Owner == owner {
		delete(c.known, name)
	}
	c.wake()
	return nil
}

// Publish puts a message in a queue of ours, and returns once the queue has it.
//
// It takes the whole description and not only a name, so that the queue exists and
// is read, whoever comes first.
func (c *Controller) Publish(ctx context.Context, r Registration, body []byte) error {
	q, err := c.prepare(ctx, r, body)
	if err != nil {
		return err
	}
	return q.Publish(ctx, body)
}

// PublishAndWait is Publish, but returns once a crash of this process can't lose the
// message any more. With queues in memory, that is when it has been handled.
func (c *Controller) PublishAndWait(ctx context.Context, r Registration, body []byte) error {
	q, err := c.prepare(ctx, r, body)
	if err != nil {
		return err
	}
	return q.PublishAndWait(ctx, body)
}

func (c *Controller) prepare(ctx context.Context, r Registration, body []byte) (Queue, error) {
	switch {
	case r.External || r.Driver != "" && r.Driver != c.backends.Own || r.Attributes != nil:
		return nil, fmt.Errorf("the queue %s isn't ours to publish to", r.Name())
	case len(body) == 0 || len(body) > MaxBody:
		return nil, fmt.Errorf("a message for the queue %s has %d bytes, and must have 1 to %d", r.Name(), len(body), MaxBody)
	case !utf8.Valid(body):
		return nil, fmt.Errorf("a message for the queue %s is not text", r.Name())
	}
	r, err := c.complete(r)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	have, known := c.known[r.Name()]
	c.mu.Unlock()
	if !known || !have.Equal(r) {
		if err := c.Register(ctx, r); err != nil {
			return nil, err
		}
	}
	b, err := c.broker(ctx, r)
	if err != nil {
		return nil, err
	}
	return b.Queue(c.prefix + r.Name()), nil
}

// List returns every registered queue.
func (c *Controller) List(ctx context.Context) ([]Registered, error) {
	rows, err := c.db.Queue.Query().Order(entqueue.ByName(), entqueue.ByDriver()).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to read the queues: %w", err)
	}
	out := make([]Registered, len(rows))
	for i, row := range rows {
		out[i] = registered(row)
	}
	return out, nil
}

func registered(row *ent.Queue) Registered {
	return Registered{ID: row.ID, CreatedAt: row.CreatedAt, Registration: Registration{
		Owner: Owner{Kind: row.OwnerKind, ID: row.OwnerID}, Purpose: row.Purpose,
		External: row.External, Driver: row.Driver, Attributes: row.Attributes, JobGroup: row.JobGroup,
		sealed: row.Secrets,
	}}
}

// Open returns a registered queue for reading. A queue of ours is made if it is
// gone, as one in memory is after a restart.
func (c *Controller) Open(ctx context.Context, r Registration) (Queue, error) {
	q, _, err := c.open(ctx, r)
	return q, err
}

// find returns a queue without contacting it.
func (c *Controller) find(ctx context.Context, r Registration) (Queue, error) {
	b, err := c.broker(ctx, r)
	if err != nil {
		return nil, err
	}
	if !r.External {
		return b.Queue(c.prefix + r.Name()), nil
	}
	q, err := b.External(r.Attributes)
	if err != nil {
		return nil, fmt.Errorf("the queue can't be used: %w", err)
	}
	return q, nil
}

// open also returns the attributes to register.
func (c *Controller) open(ctx context.Context, r Registration) (Queue, Attributes, error) {
	q, err := c.find(ctx, r)
	if err != nil || r.External {
		return q, r.Attributes, err
	}
	attributes, err := q.Create(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create the queue %s%s: %w", c.prefix, r.Name(), err)
	}
	return q, attributes, nil
}

// checkTimeout bounds looking whether a queue can be reached.
const checkTimeout = 15 * time.Second

// Check returns why a registered queue can't be used right now.
func (c *Controller) Check(ctx context.Context, r Registration) error {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	q, err := c.find(ctx, r)
	if err != nil {
		return err
	}
	return q.Check(ctx)
}

// KeyFields says how to ask for the keys of a queue that has its own. For any other it
// returns nothing.
func (c *Controller) KeyFields(r Registration) []form.Field {
	if keyed, ok := c.backends.Drivers[r.Driver].(Keyed); ok && r.OwnKeys() {
		return keyed.KeyFields()
	}
	return nil
}

// ChangeKeys replaces the keys of a queue that has its own, if the new ones work.
func (c *Controller) ChangeKeys(ctx context.Context, id string, keys map[string]string) (Registered, error) {
	row, err := c.db.Queue.Get(ctx, id)
	if ent.IsNotFound(err) {
		return Registered{}, fmt.Errorf("%w: queue %q", apperr.ErrNotFound, id)
	}
	if err != nil {
		return Registered{}, err
	}
	r := registered(row)
	if c.KeyFields(r.Registration) == nil {
		return r, fmt.Errorf("%w: this queue has no keys of its own, but uses those in the settings of the server", apperr.ErrConflict)
	}
	r.Keys, r.sealed = keys, ""
	if _, err := c.complete(r.Registration); err != nil {
		return r, err
	}
	if err := c.Check(ctx, r.Registration); err != nil {
		return r, fmt.Errorf("%w: the queue can't be reached with these keys: %w", apperr.ErrInvalid, err)
	}
	if r.sealed, err = c.sealKeys(r.Registration); err != nil {
		return r, err
	}
	r.Keys = nil
	if err := c.db.Queue.UpdateOneID(id).SetSecrets(r.sealed).Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			err = fmt.Errorf("%w: queue %q", apperr.ErrNotFound, id)
		}
		return r, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wake()
	return r, nil
}

// Find returns the queue that an owner has for a purpose. ok is false if none is
// registered.
func (c *Controller) Find(ctx context.Context, owner Owner, purpose string) (r Registered, ok bool, err error) {
	row, err := c.db.Queue.Query().
		Where(entqueue.OwnerKind(owner.Kind), entqueue.OwnerID(owner.ID), entqueue.Purpose(purpose)).
		Order(entqueue.ByCreatedAt()).First(ctx)
	if ent.IsNotFound(err) {
		return Registered{}, false, nil
	}
	if err != nil {
		return Registered{}, false, fmt.Errorf("failed to look for the queue of %s: %w", owner, err)
	}
	return registered(row), true, nil
}

// Delete unregisters a queue, and removes it with everything in it if it is ours. If
// that fails, it stays registered, but nobody reads it any more.
func (c *Controller) Delete(ctx context.Context, owner Owner, purpose string) error {
	for {
		r, ok, err := c.Find(ctx, owner, purpose)
		if err != nil || !ok {
			return err
		}
		if !r.External {
			// First of all, because a worker makes a queue again that is gone and that it
			// should read.
			if err := c.db.Queue.UpdateOneID(r.ID).SetJobGroup("").Exec(ctx); err != nil && !ent.IsNotFound(err) {
				return err
			}
			c.mu.Lock()
			c.wake()
			c.mu.Unlock()
			q, err := c.find(ctx, r.Registration)
			if err == nil {
				err = q.Delete(ctx)
			}
			if err != nil {
				return fmt.Errorf("the queue %s can't be deleted: %w", r.Name(), err)
			}
		}
		if err := c.Unregister(ctx, owner, purpose); err != nil {
			return err
		}
	}
}

// Own is the driver of our own queues.
func (c *Controller) Own() string { return c.backends.Own }

// Changed returns a channel that is closed when this process next registers or
// removes a queue. What other processes do shows only in List.
func (c *Controller) Changed() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.changed
}

func (c *Controller) wake() {
	close(c.changed)
	c.changed = make(chan struct{})
}
