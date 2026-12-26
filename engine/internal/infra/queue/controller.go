package queue

import (
	"context"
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
	// External says that somebody else made the queue, such as the events of a bucket,
	// so this server only reads it. It needs a Driver and Attributes. A queue of ours
	// gets both from the Controller.
	External   bool
	Driver     string
	Attributes Attributes
	// JobGroup is the group whose jobs handle the messages, or empty if none does.
	JobGroup string
}

// Name is what the queue is called. Nobody can choose another one, and the
// Controller refuses one that somebody else has.
func (r Registration) Name() string { return r.Owner.Kind + "_" + r.Owner.ID + "_" + r.Purpose }

// Equal says whether two registrations are the same in everything.
func (r Registration) Equal(other Registration) bool {
	return r.Owner == other.Owner && r.Purpose == other.Purpose && r.External == other.External &&
		r.Driver == other.Driver && r.JobGroup == other.JobGroup && maps.Equal(r.Attributes, other.Attributes)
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
	prefix   string
	backends Backends
	brokers  map[string]*lazyBroker

	mu sync.Mutex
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
func NewController(ctx context.Context, d *db.DB, clusterID string, b Backends) (*Controller, error) {
	c := &Controller{
		db: d, prefix: "platrium-" + clusterID + "-", backends: b, brokers: map[string]*lazyBroker{},
		known: map[string]Registration{}, changed: make(chan struct{}),
	}
	for name, drv := range b.Drivers {
		c.brokers[name] = &lazyBroker{driver: drv}
	}
	if err := c.usable(b.Own); err != nil {
		return nil, err
	}
	if _, err := c.broker(ctx, b.Own); err != nil {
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

func (c *Controller) broker(ctx context.Context, name string) (Broker, error) {
	l := c.brokers[name]
	if l == nil {
		return nil, fmt.Errorf("unknown queue driver: %q", name)
	}
	b, err := l.open(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to open the %s queues: %w", name, err)
	}
	return b, nil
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
	if !r.External {
		c.known[r.Name()] = asked
	}
	if changed {
		c.wake()
	}
	return nil
}

// complete checks a registration and fills in our own driver.
func (c *Controller) complete(r Registration) (Registration, error) {
	if !validKind.MatchString(r.Owner.Kind) || !validID.MatchString(r.Owner.ID) || !validPurpose.MatchString(r.Purpose) || len(r.Name()) > maxName {
		return r, fmt.Errorf("%q can't be the name of a queue: the owner and the purpose may only have letters, digits and underscores, %d in all", r.Name(), maxName)
	}
	if !r.External {
		if r.Driver != "" && r.Driver != c.backends.Own || r.Attributes != nil {
			return r, fmt.Errorf("the queue %s is ours, so its driver and attributes can't be chosen", r.Name())
		}
		r.Driver = c.backends.Own
	}
	return r, c.usable(r.Driver)
}

// save writes the row of a queue, and says whether that changed anything.
func (c *Controller) save(ctx context.Context, r Registration) (changed bool, err error) {
	for range 5 {
		row, err := c.db.Queue.Query().Where(entqueue.Name(r.Name()), entqueue.Driver(r.Driver)).Only(ctx)
		if ent.IsNotFound(err) {
			err = c.db.Queue.Create().SetName(r.Name()).SetDriver(r.Driver).
				SetOwnerKind(r.Owner.Kind).SetOwnerID(r.Owner.ID).SetPurpose(r.Purpose).
				SetExternal(r.External).SetAttributes(r.Attributes).SetJobGroup(r.JobGroup).Exec(ctx)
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
		if have.Equal(r) {
			return false, nil
		}
		err = c.db.Queue.UpdateOne(row).SetExternal(r.External).SetAttributes(r.Attributes).SetJobGroup(r.JobGroup).Exec(ctx)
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
	case r.External:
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
	b, err := c.broker(ctx, r.Driver)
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
	}}
}

// Open returns a registered queue for reading. A queue of ours is made if it is
// gone, as one in memory is after a restart.
func (c *Controller) Open(ctx context.Context, r Registration) (Queue, error) {
	q, _, err := c.open(ctx, r)
	return q, err
}

// open also returns the attributes to register.
func (c *Controller) open(ctx context.Context, r Registration) (Queue, Attributes, error) {
	b, err := c.broker(ctx, r.Driver)
	if err != nil {
		return nil, nil, err
	}
	if r.External {
		q, err := b.External(r.Attributes)
		if err != nil {
			return nil, nil, fmt.Errorf("the queue %s can't be used: %w", r.Name(), err)
		}
		return q, r.Attributes, nil
	}
	q := b.Queue(c.prefix + r.Name())
	attributes, err := q.Create(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create the queue %s%s: %w", c.prefix, r.Name(), err)
	}
	return q, attributes, nil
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
