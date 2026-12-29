// Package audit is how the rest of the server says what somebody did, for the audit logs of
// organizations. Where events go is up to the edition, which brings a Recorder. Without one,
// all of this does nothing.
//
// Who is calling, from where and with which credential is in the context of a request, so
// that code only says what happened.
package audit

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/telemetry"
)

// Outcome is how something ended.
type Outcome string

const (
	OK      Outcome = "ok"
	Refused Outcome = "refused"
	Failed  Outcome = "failed"
	// Started is something whose end is an event of its own.
	Started Outcome = "started"
)

// Party is somebody or something in an event. Its name is what it was called then.
type Party struct {
	Type string `json:"type,omitempty"`
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

// User is a person.
func User(id, email string) Party { return Party{"user", id, email} }

// Group is a set of people.
func Group(id, name string) Party { return Party{"group", id, name} }

// System is the server itself, doing something that nobody asked for just then.
var System = Party{Type: "system"}

// visitor is somebody who isn't signed in.
var visitor = Party{Type: "visitor"}

// Native is the organization that runs the server, for events whose maker doesn't know its ID.
const Native = "native"

// Event is something that somebody did. It never has the contents of files, passwords,
// tokens or keys in it.
type Event struct {
	ID   string    `json:"id"`
	Time time.Time `json:"time"`
	// TenantID is the organization that gets the event: that of the actor if it is empty.
	TenantID string  `json:"tenant_id"`
	Action   Action  `json:"action"`
	Outcome  Outcome `json:"outcome"` // OK if it is empty
	// Reason is why it was refused or failed.
	Reason string `json:"reason,omitempty"`
	// Actor and Credential are those of the request if they are empty.
	Actor      Party `json:"actor"`
	Credential Party `json:"credential"`
	// Address and Client are where the request came from.
	Address string  `json:"address,omitempty"`
	Client  string  `json:"client,omitempty"`
	TraceID string  `json:"trace_id,omitempty"`
	Item    Party   `json:"item"`
	Details Details `json:"details,omitempty"`

	// Always records the event even if the events of its organization go nowhere.
	Always bool `json:"-"`
}

// Details are the few more things that an event tells.
type Details map[string]string

// maxText is how many bytes of a text go into an event.
const maxText = 1024

// Change adds what something was and is now, unless that is the same.
func (d Details) Change(name string, before, after any) {
	if b, a := text(before), text(after); a != b {
		d[name+".old"], d[name+".new"] = b, a
	}
}

func text(v any) string {
	switch v := v.(type) {
	case []string:
		return strings.Join(v, ", ")
	case *int64:
		if v == nil {
			return "unlimited"
		}
		return strconv.FormatInt(*v, 10)
	}
	return fmt.Sprint(v)
}

func short(s string) string {
	s = strings.ToValidUTF8(s, "?")
	if len(s) <= maxText {
		return s
	}
	cut := maxText
	for !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// Recorder takes events to where they go.
type Recorder interface {
	// Wants says whether the events of an organization go anywhere. It is asked often, so it
	// answers from memory.
	Wants(tenantID string) bool
	// Record returns once a crash of this process can't lose the events any more.
	Record(ctx context.Context, events ...Event) error
}

// Log is what a process records its events with. A nil Log records nothing.
type Log struct {
	recorder Recorder

	mu sync.Mutex
	// seen is until when looking at the same thing again isn't an event of its own.
	seen map[string]time.Time
	// refusals has those that were recorded in the last refusedEvery.
	refusals map[string]*refusal
}

// New returns the log of a process. recorder is nil if the edition has none.
func New(recorder Recorder) *Log {
	if recorder == nil {
		return nil
	}
	return &Log{recorder: recorder, seen: map[string]time.Time{}, refusals: map[string]*refusal{}}
}

// caller is who the events of a context are about.
type caller struct {
	log               *Log
	address, client   string
	tenantID          string
	actor, credential Party
}

type contextKey struct{}

func from(ctx context.Context) (c caller, on bool) {
	c, _ = ctx.Value(contextKey{}).(caller)
	return c, c.log != nil
}

// Middleware makes the events of a request known to the log. address finds out where a
// request came from, and program what sent it.
func (l *Log) Middleware(address func(*http.Request) netip.Addr, program func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if l == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := caller{log: l, address: address(r).String(), client: short(program(r))}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), contextKey{}, c)))
		})
	}
}

// Background returns a context for what the server does by itself.
func (l *Log) Background(ctx context.Context) context.Context {
	if l == nil {
		return ctx
	}
	return context.WithValue(ctx, contextKey{}, caller{log: l, tenantID: Native, actor: System})
}

// As says who the caller is, and which organization is theirs.
func As(ctx context.Context, tenantID string, actor, credential Party) context.Context {
	c, on := from(ctx)
	if !on {
		return ctx
	}
	c.tenantID, c.actor, c.credential = tenantID, actor, credential
	return context.WithValue(ctx, contextKey{}, c)
}

// By says whether the caller is this user.
func By(ctx context.Context, userID string) bool {
	c, _ := from(ctx)
	return c.actor.ID == userID
}

// Wanted says whether an event of an organization would go anywhere. Ask it only before work
// that nothing but the event needs.
func Wanted(ctx context.Context, tenantID string) bool {
	c, on := from(ctx)
	return on && c.log.recorder.Wants(tenantID)
}

func newID() string { return nanoid.Must() }

// complete fills in what the context knows, and says whether anybody wants the event.
func (c caller) complete(ctx context.Context, e Event) (Event, bool) {
	if e.TenantID == "" {
		e.TenantID = c.tenantID
	}
	if e.TenantID == "" || !e.Always && !c.log.recorder.Wants(e.TenantID) {
		return e, false
	}
	e.ID, e.Time = newID(), time.Now().UTC()
	e.Address, e.Client = c.address, c.client
	if e.Outcome == "" {
		e.Outcome = OK
	}
	if e.Actor == (Party{}) {
		if e.Actor = c.actor; e.Actor == (Party{}) {
			e.Actor = visitor
		}
	}
	if e.Credential == (Party{}) {
		e.Credential = c.credential
	}
	if parts := strings.Split(telemetry.Link(ctx), "-"); len(parts) > 1 {
		e.TraceID = parts[1]
	}
	e.Reason, e.Actor.Name, e.Credential.Name, e.Item.Name = short(e.Reason), short(e.Actor.Name), short(e.Credential.Name), short(e.Item.Name)
	details := make(Details, len(e.Details))
	for name, value := range e.Details {
		details[name] = short(value)
	}
	e.Details = details
	return e, true
}

// Filled returns an event as it would be recorded, for somebody who sends it by themselves.
func Filled(ctx context.Context, e Event) (Event, bool) {
	c, on := from(ctx)
	if !on {
		return e, false
	}
	e.Always = true
	return c.complete(ctx, e)
}

func (c caller) completeAll(ctx context.Context, events []Event) []Event {
	var out []Event
	for _, e := range events {
		if e, wanted := c.complete(ctx, e); wanted {
			out = append(out, e)
		}
	}
	return out
}

// InTx records what a transaction changes, right before it is committed. If that doesn't
// work, nothing is changed. If the commit fails after that, the same events are recorded
// again as failed.
func InTx(ctx context.Context, tx *ent.Tx, events ...Event) {
	c, on := from(ctx)
	if !on {
		return
	}
	if events = c.completeAll(ctx, events); len(events) == 0 {
		return
	}
	tx.OnCommit(func(next ent.Committer) ent.Committer {
		return ent.CommitFunc(func(txCtx context.Context, tx *ent.Tx) error {
			if err := c.log.recorder.Record(ctx, events...); err != nil {
				return unrecorded(err)
			}
			err := next.Commit(txCtx, tx)
			if err != nil {
				failed(events, "the change could not be saved")
				c.log.note(ctx, events)
			}
			return err
		})
	})
}

func unrecorded(err error) error { return fmt.Errorf("the audit log can't record this: %w", err) }

func failed(events []Event, reason string) {
	for i := range events {
		events[i].Outcome, events[i].Reason = Failed, reason
	}
}

// Around records something that no transaction can undo: that it starts, without which it
// isn't done, and how it ended, with the same ID.
func Around(ctx context.Context, e Event, do func() error) error {
	c, on := from(ctx)
	if !on {
		return do()
	}
	outcome := e.Outcome
	e.Outcome = Started
	e, wanted := c.complete(ctx, e)
	if !wanted {
		return do()
	}
	if err := c.log.recorder.Record(ctx, e); err != nil {
		return unrecorded(err)
	}
	err := do()
	e.Time, e.Outcome = time.Now().UTC(), outcome
	if outcome == "" {
		e.Outcome = OK
	}
	if err != nil {
		e.Outcome, e.Reason = Failed, "it did not work"
	}
	c.log.note(ctx, []Event{e})
	return err
}

// Note records something that happened already, or that has to go on without the audit log,
// such as signing in. If it can't be recorded, the log of the process says so.
func Note(ctx context.Context, events ...Event) {
	c, on := from(ctx)
	if !on {
		return
	}
	if events = c.completeAll(ctx, events); len(events) > 0 {
		c.log.note(ctx, events)
	}
}

func (l *Log) note(ctx context.Context, events []Event) {
	if err := l.recorder.Record(context.WithoutCancel(ctx), events...); err != nil {
		for _, e := range events {
			log.Printf("audit: %s of the organization %s was not recorded: %v", e.Action, e.TenantID, err)
		}
	}
}

const (
	// seenFor is how long looking at the same thing again isn't another event. Programs load
	// what they show again and again.
	seenFor = 15 * time.Minute
	maxSeen = 10_000
)

// who tells callers apart.
func (c caller) who() string {
	return strings.Join([]string{c.actor.ID, c.credential.ID, c.address}, "\x00")
}

// first says whether this caller hasn't looked at something in the last while.
func (c caller) first(what string) bool {
	key, now := c.who()+"\x00"+what, time.Now()
	c.log.mu.Lock()
	defer c.log.mu.Unlock()
	if now.Before(c.log.seen[key]) {
		return false
	}
	if len(c.log.seen) >= maxSeen {
		clear(c.log.seen)
	}
	c.log.seen[key] = now.Add(seenFor)
	return true
}

func adminParty(what string) Party { return Party{Type: "admin_data", ID: what, Name: adminData[what]} }

// Viewed records that an administrator looked at something. what is the name of the query.
func Viewed(ctx context.Context, what string) {
	if c, on := from(ctx); on && c.log.recorder.Wants(c.tenantID) && c.first(what) {
		Note(ctx, Event{Action: AdminViewed, Item: adminParty(what)})
	}
}
