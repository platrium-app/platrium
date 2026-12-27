//go:build ee

package auditlog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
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
	// maxWaiting is how many events may wait for one organization, so that it can't fill the
	// memory of all.
	maxWaiting = 1_000_000

	sendAtOnce, sendBatch = 8, 50
	sendTimeout           = 10 * time.Second
	// maxRequests is how many requests one organization makes in a turn. Only looking for
	// events that a destination refuses takes that many.
	maxRequests = 40
	// maxRequest is how many bytes of events are sent together, as they are in the queue.
	maxRequest = 1 << 20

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
		m := message{place: i}
		var raw []json.RawMessage
		err := json.Unmarshal(a.Events, &raw)
		for _, r := range raw {
			w := event{raw: r}
			err = errors.Join(err, json.Unmarshal(r, &w.Event))
			m.events = append(m.events, w)
		}
		if err != nil {
			log.Printf("audit: events of the organization %s can't be read: %v", a.Tenant, err)
			continue
		}
		messages[a.Tenant] = append(messages[a.Tenant], m)
	}
	later := &worker.Later{Which: map[int]time.Duration{}, Err: errors.New("these events have to wait")}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for tenantID, all := range messages {
		wg.Go(func() {
			if wait, held := j.service.deliver(ctx, tenantID, all); held {
				mu.Lock()
				defer mu.Unlock()
				for _, m := range all {
					later.Which[m.place] = wait
				}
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

// event is an event with how it is in the queue.
type event struct {
	audit.Event
	raw json.RawMessage
}

// message is events that were queued together.
type message struct {
	place  int
	events []event
}

// deliver sends the events of one organization. If the messages are held, they have to be tried
// again after wait. Otherwise they are done: what is in them was sent, is lost, or is in the
// queue in other messages.
func (s *Service) deliver(ctx context.Context, tenantID string, messages []message) (wait time.Duration, held bool) {
	var events []event
	for _, m := range messages {
		events = append(events, m.events...)
	}
	left := 0
	defer func() { s.waiting.add(context.WithoutCancel(ctx), tenantID, left-len(events)) }()

	// Also if it is off by now, since these are from before that.
	row, err := s.db.AuditDestination.Query().Where(auditdestination.TenantID(tenantID)).Only(ctx)
	if ent.IsNotFound(err) {
		return 0, false // an administrator deleted it
	}
	if err != nil {
		log.Printf("audit: failed to read where to send events: %v", err)
		left = len(events)
		return retryAfter, true
	}
	if s.waiting.full(ctx, tenantID) {
		s.lose(ctx, row, events, fmt.Sprintf("more than %d wait", maxWaiting))
		return 0, false
	}
	rest := events
	if wait = s.turns.begin(tenantID, s.now()); wait == 0 {
		var slow bool
		rest, slow, err = s.send(ctx, row, events)
		if ctx.Err() != nil { // the worker stops, and everything comes back
			s.turns.end(tenantID, s.now(), false, slow)
			left = len(events)
			return 0, true
		}
		if wait = s.turns.end(tenantID, s.now(), err != nil, slow); err != nil {
			s.fails(ctx, row, err)
		}
	}
	left, held = s.park(ctx, row, messages, rest)
	return wait, held
}

// send sends events until all are sent or the turn is over, and returns what is left. After an
// error, the destination takes nothing.
func (s *Service) send(ctx context.Context, row *ent.AuditDestination, events []event) (rest []event, slow bool, err error) {
	to, err := s.open(row)
	if err != nil {
		return events, false, err
	}
	// The parts still to send, the next one last. One that is refused is looked at in halves,
	// since that may be about a single event.
	parts := split(events, maxRequest)
	slices.Reverse(parts)
	var refused []event
	taken, why := false, error(nil)
	begun := time.Now()
	for n := 0; len(parts) > 0 && n < maxRequests && time.Since(begun) < sendTimeout; n++ {
		part := parts[len(parts)-1]
		parts = parts[:len(parts)-1]
		plain := make([]audit.Event, len(part))
		for i, e := range part {
			plain[i] = e.Event
		}
		asked := time.Now()
		lost, sendErr := to.send(ctx, plain)
		slow = slow || time.Since(asked) > slowAfter
		switch {
		case errors.Is(sendErr, errRefused) && len(part) > 1:
			why = sendErr
			parts = append(parts, part[len(part)/2:], part[:len(part)/2])
		case errors.Is(sendErr, errRefused):
			why = sendErr
			refused = append(refused, part...)
		case sendErr != nil:
			parts, err = append(parts, part), sendErr
			n = maxRequests
		default:
			taken = true
			telemetry.AuditEvents.Add(ctx, len(part)-lost, "sent")
			if lost > 0 {
				s.lose(ctx, row, part[:lost], "the destination didn't want them")
			}
		}
	}
	for _, part := range slices.Backward(parts) {
		rest = append(rest, part...)
	}
	if taken {
		s.works(ctx, row)
		// It takes others, so sending these again won't help.
		if len(refused) > 0 {
			log.Printf("audit: events of the organization %s were refused: %v", row.TenantID, why)
			s.lose(ctx, row, refused, "the destination refused them")
		}
		return rest, slow, err
	}
	if err == nil {
		err = why
	}
	return append(refused, rest...), slow, err
}

// split divides events into parts of at most size bytes, or one event.
func split(events []event, size int) (parts [][]event) {
	for len(events) > 0 {
		n, sum := 0, 0
		for n < len(events) && (n == 0 || sum+len(events[n].raw) < size) {
			sum += len(events[n].raw) + 1
			n++
		}
		parts, events = append(parts, events[:n]), events[n:]
	}
	return parts
}

// park has events wait in the queue that are left of messages, and returns how many. Either the
// messages are held, or the events are in new ones: a few large ones, so that even much that
// waits is few messages.
func (s *Service) park(ctx context.Context, row *ent.AuditDestination, messages []message, rest []event) (left int, held bool) {
	all := 0
	for _, m := range messages {
		all += len(m.events)
	}
	var old, kept []event
	for _, e := range rest {
		if s.now().Sub(e.Time) > keepFor {
			old = append(old, e)
		} else {
			kept = append(kept, e)
		}
	}
	if len(kept) == 0 || len(kept) < all || 2*len(split(kept, maxMessage)) <= len(messages) {
		if err := s.publish(context.WithoutCancel(ctx), row.TenantID, kept); err != nil {
			log.Printf("audit: failed to put events back: %v", err)
			return all, true // some may be sent twice, which their IDs show
		}
		if len(old) > 0 {
			s.lose(ctx, row, old, fmt.Sprintf("they are more than %d days old", int(keepFor.Hours()/24)))
		}
		return len(kept), false
	}
	return all, true
}

// publish puts events of an organization in the queue.
func (s *Service) publish(ctx context.Context, tenantID string, events []event) error {
	for _, part := range split(events, maxMessage) {
		raw := make([]json.RawMessage, len(part))
		for i, e := range part {
			raw[i] = e.raw
		}
		all, err := json.Marshal(raw)
		if err != nil {
			return err
		}
		if err := s.request(ctx, SendArgs{Tenant: tenantID, Events: all}); err != nil {
			return err
		}
	}
	return nil
}

// lose notes that events are lost, so that administrators see it.
func (s *Service) lose(ctx context.Context, row *ent.AuditDestination, events []event, why string) {
	n, from, to := len(events), events[0].Time, events[0].Time
	for _, e := range events {
		if e.Time.Before(from) {
			from = e.Time
		}
		if e.Time.After(to) {
			to = e.Time
		}
	}
	telemetry.AuditEvents.Add(ctx, n, "dropped")
	log.Printf("audit: %d events of the organization %s are lost: %s", n, row.TenantID, why)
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
