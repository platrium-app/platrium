//go:build ee

package auditlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"platrium/internal/audit"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/auditdestination"
	"platrium/internal/infra/telemetry"
	"platrium/internal/worker"
)

const (
	// keepFor is how old events get while their destination doesn't work.
	keepFor = 3 * 24 * time.Hour
	// maxWaiting is how many events may wait for one organization whose destination doesn't
	// work, so that it can't fill the memory of all.
	maxWaiting = 1_000_000

	sendAtOnce, sendBatch = 4, 100
	sendTimeout           = 10 * time.Second
	// maxRequest is how many bytes of events are sent together, as they are in the queue.
	maxRequest = 1 << 20

	// After a failure, one request is tried after a time that doubles between these two.
	retryAfter, retryAtMost = 10 * time.Second, 15 * time.Minute
	// saveSuccessEvery is how often it is saved that a destination works.
	saveSuccessEvery = time.Minute
)

// SendArgs are events of one organization. Unlike other jobs, this one is given all it needs,
// since the events are nowhere else.
type SendArgs struct {
	Tenant string          `json:"tenant" help:"The ID of the organization."`
	Events json.RawMessage `json:"events" help:"The events."`
}

func (SendArgs) JobName() string { return "send_audit_events" }

// Send sends events to where their organization wants them.
type Send struct{ service *Service }

func (*Send) Description() string {
	return "Sends the audit logs of organizations to where they want them."
}

func (j *Send) Run(ctx context.Context, args SendArgs) (string, error) {
	return "", j.RunBatch(ctx, []SendArgs{args})
}

// RunBatch sends the events of all organizations at once, so that none waits for another's
// destination.
func (j *Send) RunBatch(ctx context.Context, args []SendArgs) error {
	messages := map[string][]message{}
	for i, a := range args {
		m := message{place: i, size: len(a.Events)}
		if err := json.Unmarshal(a.Events, &m.events); err != nil {
			log.Printf("audit: events of the organization %s can't be read: %v", a.Tenant, err)
			continue
		}
		messages[a.Tenant] = append(messages[a.Tenant], m)
	}
	later := &worker.Later{Which: map[int]time.Duration{}, Err: errors.New("the destination doesn't work")}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for tenantID, all := range messages {
		wg.Go(func() {
			held, wait := j.service.deliver(ctx, tenantID, all)
			mu.Lock()
			defer mu.Unlock()
			for _, m := range held {
				later.Which[m.place] = wait
			}
		})
	}
	wg.Wait()
	switch {
	case ctx.Err() != nil:
		return context.Cause(ctx) // some may be sent twice, which their IDs show
	case len(later.Which) > 0:
		return later
	}
	return nil
}

// message is events that were queued together.
type message struct {
	place, size int
	events      []audit.Event
}

func count(messages []message) (n int) {
	for _, m := range messages {
		n += len(m.events)
	}
	return n
}

// deliver sends the events of one organization, and returns the messages that have to be tried
// again, and when. All others are done, because they were sent or because they are lost.
func (s *Service) deliver(ctx context.Context, tenantID string, messages []message) (held []message, wait time.Duration) {
	defer func() { s.waiting.add(context.WithoutCancel(ctx), tenantID, count(held)-count(messages)) }()

	// Also if it is off by now, since these are from before that.
	row, err := s.db.AuditDestination.Query().Where(auditdestination.TenantID(tenantID)).Only(ctx)
	if ent.IsNotFound(err) {
		return nil, 0 // an administrator deleted it
	}
	if err != nil {
		log.Printf("audit: failed to read where to send events: %v", err)
		return messages, retryAfter
	}
	b := s.breaker(tenantID)
	if wait := b.wait(s.now()); wait > 0 {
		return s.keep(ctx, row, messages, true), wait
	}
	to, err := s.open(row)
	var refused, rest []message
	if err != nil {
		rest = messages
	} else {
		refused, rest, err = s.try(ctx, row, to, messages)
	}
	switch {
	case ctx.Err() != nil:
		return messages, 0
	case err != nil:
		wait = b.failed(s.now())
		s.fails(ctx, row, err)
		return s.keep(ctx, row, append(refused, rest...), true), wait
	case len(refused) < len(messages):
		b.worked()
		s.works(ctx, row)
	case s.nothingSince(row, refused):
		// It isn't about these events.
		s.fails(ctx, row, errRefused)
	}
	return s.keep(ctx, row, refused, false), retryAtMost
}

// try sends messages, and returns those that the destination refused. After any other error, rest
// is what it doesn't have.
func (s *Service) try(ctx context.Context, row *ent.AuditDestination, to destination, messages []message) (refused, rest []message, err error) {
	for len(messages) > 0 {
		n, size := 1, messages[0].size
		for n < len(messages) && size+messages[n].size <= maxRequest {
			size += messages[n].size
			n++
		}
		var events []audit.Event
		for _, m := range messages[:n] {
			events = append(events, m.events...)
		}
		lost, err := to.send(ctx, events)
		switch {
		case errors.Is(err, errRefused) && n > 1:
			// It may be about one of them.
			for i := range n {
				no, rest, err := s.try(ctx, row, to, messages[i:i+1])
				refused = append(refused, no...)
				if err != nil {
					return refused, append(rest, messages[i+1:]...), err
				}
			}
		case errors.Is(err, errRefused):
			log.Printf("audit: events of the organization %s were refused: %v", row.TenantID, err)
			refused = append(refused, messages[0])
		case err != nil:
			return refused, messages, err
		default:
			telemetry.AuditEvents.Add(ctx, len(events)-lost, "sent")
			if lost > 0 {
				s.lose(ctx, row, lost, messages[:n], "the destination didn't want them")
			}
		}
		messages = messages[n:]
	}
	return refused, nil, nil
}

// nothingSince says whether a destination that refuses these messages has taken nothing for
// some time either.
func (s *Service) nothingSince(row *ent.AuditDestination, refused []message) bool {
	_, newest := span(refused)
	return s.now().Sub(newest) > retryAtMost/2 && (row.LastSuccessAt == nil || row.LastSuccessAt.Before(newest))
}

// span returns when the first and the last event of messages happened.
func span(messages []message) (from, to time.Time) {
	for _, m := range messages {
		for _, e := range m.events {
			if from.IsZero() || e.Time.Before(from) {
				from = e.Time
			}
			if e.Time.After(to) {
				to = e.Time
			}
		}
	}
	return from, to
}

// keep returns the messages to try again. Those that are too old are lost, and all of them if
// too much waits. That is only for a destination that takes nothing.
func (s *Service) keep(ctx context.Context, row *ent.AuditDestination, messages []message, limited bool) []message {
	if len(messages) == 0 {
		return nil
	}
	if limited && s.waiting.full(ctx, row.TenantID) {
		s.lose(ctx, row, count(messages), messages, fmt.Sprintf("more than %d events wait", maxWaiting))
		return nil
	}
	var kept, old []message
	for _, m := range messages {
		if _, newest := span([]message{m}); s.now().Sub(newest) > keepFor {
			old = append(old, m)
		} else {
			kept = append(kept, m)
		}
	}
	if len(old) > 0 {
		s.lose(ctx, row, count(old), old, fmt.Sprintf("they are more than %d days old", int(keepFor.Hours()/24)))
	}
	return kept
}

// lose notes that events are lost, so that administrators see it.
func (s *Service) lose(ctx context.Context, row *ent.AuditDestination, n int, messages []message, why string) {
	telemetry.AuditEvents.Add(ctx, n, "dropped")
	log.Printf("audit: %d events of the organization %s are lost: %s", n, row.TenantID, why)
	from, to := span(messages)
	mine := auditdestination.ID(row.ID)
	for _, u := range []*ent.AuditDestinationUpdate{
		s.db.AuditDestination.Update().Where(mine).AddDropped(int64(n)),
		s.db.AuditDestination.Update().SetDroppedFrom(from).
			Where(mine, auditdestination.Or(auditdestination.DroppedFromIsNil(), auditdestination.DroppedFromGT(from))),
		s.db.AuditDestination.Update().SetDroppedTo(to).
			Where(mine, auditdestination.Or(auditdestination.DroppedToIsNil(), auditdestination.DroppedToLT(to))),
	} {
		if err := u.Exec(ctx); err != nil {
			log.Printf("audit: failed to save that events are lost: %v", err)
		}
	}
	s.changed()
}

// fails notes that a destination doesn't work, and why.
func (s *Service) fails(ctx context.Context, row *ent.AuditDestination, why error) {
	log.Printf("audit: the events of the organization %s can't be sent, trying again later: %v", row.TenantID, why)
	mine := auditdestination.ID(row.ID)
	n, err := s.db.AuditDestination.Update().Where(mine, auditdestination.FailingSinceIsNil()).
		SetFailingSince(s.now().UTC()).SetProblem(shown(why)).SetDropped(0).ClearDroppedFrom().ClearDroppedTo().Save(ctx)
	if err == nil && n == 0 {
		n, err = s.db.AuditDestination.Update().Where(mine, auditdestination.ProblemNEQ(shown(why))).SetProblem(shown(why)).Save(ctx)
	}
	if err != nil {
		log.Printf("audit: failed to save that a destination doesn't work: %v", err)
	}
	if n > 0 {
		s.changed()
	}
}

// works notes that a destination works. If it didn't before, that is an event.
func (s *Service) works(ctx context.Context, row *ent.AuditDestination) {
	now, mine := s.now().UTC(), auditdestination.ID(row.ID)
	if row.LastSuccessAt == nil || now.Sub(*row.LastSuccessAt) > saveSuccessEvery {
		if err := s.db.AuditDestination.Update().Where(mine).SetLastSuccessAt(now).Exec(ctx); err != nil {
			log.Printf("audit: failed to save that a destination works: %v", err)
		}
	}
	if row.FailingSince == nil {
		return
	}
	n, err := s.db.AuditDestination.Update().Where(mine, auditdestination.FailingSinceNotNil()).ClearFailingSince().SetProblem("").Save(ctx)
	if err != nil {
		log.Printf("audit: failed to save that a destination works again: %v", err)
	}
	if err != nil || n == 0 {
		return // another worker was faster
	}
	s.changed()
	details := audit.Details{"failing_since": row.FailingSince.UTC().Format(time.RFC3339), "dropped": fmt.Sprint(row.Dropped)}
	if row.DroppedFrom != nil && row.DroppedTo != nil {
		details["dropped_from"], details["dropped_to"] = row.DroppedFrom.UTC().Format(time.RFC3339), row.DroppedTo.UTC().Format(time.RFC3339)
	}
	audit.Note(ctx, audit.Event{
		Action: audit.DestinationWorks, TenantID: row.TenantID, Actor: audit.System, Item: party(row), Details: details, Always: true,
	})
}

// party is what the audit log says about a destination.
func party(row *ent.AuditDestination) audit.Party {
	return audit.Party{Type: "audit_destination", ID: row.ID, Name: row.Settings["endpoint"]}
}

// breaker keeps a process from trying a destination that doesn't work again and again.
type breaker struct {
	mu       sync.Mutex
	failures int
	next     time.Time
}

func (s *Service) breaker(tenantID string) *breaker {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.breakers[tenantID] == nil {
		s.breakers[tenantID] = &breaker{}
	}
	return s.breakers[tenantID]
}

// wait returns how long not to try. Once that is over, only one caller gets to.
func (b *breaker) wait(now time.Time) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failures == 0 {
		return 0
	}
	if wait := b.next.Sub(now); wait > 0 {
		return wait
	}
	b.next = now.Add(2 * sendTimeout)
	return 0
}

func (b *breaker) failed(now time.Time) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	wait := min(retryAfter<<min(b.failures, 10), retryAtMost)
	b.failures++
	b.next = now.Add(wait)
	return wait
}

func (b *breaker) worked() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failures = 0
}
