//go:build ee

// Package auditlog sends the audit log of every organization to where its administrators
// want it. The events wait in a queue, and are in no database.
package auditlog

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"

	"platrium/internal/app"
	"platrium/internal/audit"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/auditdestination"
	"platrium/internal/infra/db/ent/tenant"
	"platrium/internal/notifications"
	"platrium/internal/secrets"
	"platrium/internal/worker"
)

const (
	// recordTimeout is how long somebody waits for the queue at most.
	recordTimeout = 5 * time.Second
	// maxMessage is how many bytes of events go into one message. A queue takes a bit more.
	maxMessage = 200 << 10
	// loadEvery is how often a process looks who has an audit log, if it hears nothing.
	loadEvery = 30 * time.Second
)

// Service records the events of a process, and sends those of all processes on.
type Service struct {
	db     *db.DB
	keys   *secrets.Keyring
	client *http.Client
	// waiting counts what waits for each organization.
	waiting waiting
	// durable says that a crash of this process doesn't lose what is in the queue.
	durable bool
	// prepare gets the queue ready for request.
	prepare func(context.Context) error
	request func(context.Context, SendArgs) error
	// changed tells all processes that something about a destination changed.
	changed func()
	// listen returns a channel that hears of that.
	listen func() <-chan struct{}
	now    func() time.Time

	wants atomic.Pointer[wants]

	mu       sync.Mutex
	breakers map[string]*breaker // by organization
}

// wants is what a process knows about who has an audit log.
type wants struct {
	native  string // the ID of the organization that runs the server
	tenants map[string]bool
}

// memoryQueue is the name of the driver whose queues end with the process.
const memoryQueue = "memory"

// New returns the service of a process whose stores and queues are there.
func New(a *app.App) *Service {
	s := newService(a.DB, a.Keys, a.Config.Outbound.Client(sendTimeout))
	s.durable = a.Queues.Own() != memoryQueue
	s.waiting = waiting{redis: a.Redis, prefix: "platrium:" + a.Installation.ID + ":audit:waiting:"}
	s.prepare = func(ctx context.Context) error { return a.Jobs.Prepare(ctx, SendArgs{}.JobName()) }
	s.request = func(ctx context.Context, args SendArgs) error { return a.Jobs.Request(ctx, args) }
	s.changed = func() { a.Broker.Publish(notifications.AuditLogChanged{}) }
	s.listen = func() <-chan struct{} { return a.Broker.Follow([]string{notifications.AuditLogTopic}).Changed() }
	return s
}

func newService(d *db.DB, keys *secrets.Keyring, client *http.Client) *Service {
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Service{db: d, keys: keys, client: client, now: time.Now, breakers: map[string]*breaker{}}
}

// Extension returns what the audit log adds to a process.
func (s *Service) Extension() app.Extension {
	return app.Extension{
		Recorder: s,
		Groups: []worker.Group{{Name: "telemetry", Limit: sendAtOnce, Endless: true, Jobs: []worker.Handler{
			worker.Handle(&Send{s}, worker.Batch(sendBatch)),
		}}},
		Start: func(ctx context.Context) error {
			// Events are recorded in the middle of transactions, where nothing else can use an
			// SQLite database.
			if err := s.prepare(ctx); err != nil {
				return fmt.Errorf("failed to set up the audit log: %w", err)
			}
			if err := s.load(ctx); err != nil {
				return err
			}
			go s.follow(ctx, s.listen())
			return nil
		},
	}
}

func (s *Service) follow(ctx context.Context, changed <-chan struct{}) {
	ticker := time.NewTicker(loadEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-ticker.C:
		}
		if err := s.load(ctx); err != nil && ctx.Err() == nil {
			log.Printf("audit: %v", err)
		}
	}
}

// load reads who has an audit log.
func (s *Service) load(ctx context.Context) error {
	w := &wants{tenants: map[string]bool{}}
	var err error
	if w.native, err = s.db.Tenant.Query().Where(tenant.NativeSlotNotNil()).OnlyID(ctx); err != nil && !ent.IsNotFound(err) {
		return fmt.Errorf("failed to read who runs the server: %w", err)
	}
	ids, err := s.db.AuditDestination.Query().Where(auditdestination.Enabled(true)).Select(auditdestination.FieldTenantID).Strings(ctx)
	if err != nil {
		return fmt.Errorf("failed to read who has an audit log: %w", err)
	}
	for _, id := range ids {
		w.tenants[id] = s.durable
	}
	s.wants.Store(w)
	return nil
}

// tenant returns the ID of an organization in an event.
func (w *wants) tenant(id string) string {
	if id == audit.Native {
		return w.native
	}
	return id
}

// Wants implements audit.Recorder.
func (s *Service) Wants(tenantID string) bool {
	w := s.wants.Load()
	return w != nil && w.tenants[w.tenant(tenantID)]
}

// Record implements audit.Recorder. It puts the events in the queue.
func (s *Service) Record(ctx context.Context, events ...audit.Event) error {
	w := s.wants.Load()
	if w == nil || !s.durable {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, recordTimeout)
	defer cancel()
	byTenant := map[string][]json.RawMessage{}
	for _, e := range events {
		if e.TenantID = w.tenant(e.TenantID); e.TenantID == "" {
			continue
		}
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		byTenant[e.TenantID] = append(byTenant[e.TenantID], raw)
	}
	for id, raw := range byTenant {
		s.waiting.add(ctx, id, len(raw))
		for len(raw) > 0 {
			n, size := 0, 0
			for n < len(raw) && (n == 0 || size+len(raw[n]) <= maxMessage) {
				size += len(raw[n]) + 1
				n++
			}
			all, err := json.Marshal(raw[:n])
			if err == nil {
				err = s.request(ctx, SendArgs{Tenant: id, Events: all})
			}
			if err != nil {
				s.waiting.add(context.WithoutCancel(ctx), id, -len(raw))
				return err
			}
			raw = raw[n:]
		}
	}
	return nil
}

// waiting counts the events that wait, about: a crash at the wrong time leaves it a little off.
// Without Redis there is no count, and no limit.
type waiting struct {
	redis  redis.UniversalClient
	prefix string
}

func (w waiting) add(ctx context.Context, tenantID string, n int) {
	if w.redis == nil || n == 0 {
		return
	}
	pipe := w.redis.Pipeline()
	pipe.IncrBy(ctx, w.prefix+tenantID, int64(n))
	pipe.Expire(ctx, w.prefix+tenantID, 2*keepFor)
	if _, err := pipe.Exec(ctx); err != nil {
		log.Printf("audit: could not count what waits: %v", err)
	}
}

// full says whether more waits for an organization than may.
func (w waiting) full(ctx context.Context, tenantID string) bool {
	if w.redis == nil {
		return false
	}
	n, err := w.redis.Get(ctx, w.prefix+tenantID).Int64()
	return err == nil && n > maxWaiting
}

// boundTo is what the sealed secrets of an organization are bound to.
func boundTo(tenantID string) string { return "audit destination " + tenantID }
