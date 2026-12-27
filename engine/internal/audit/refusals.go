package audit

import (
	"context"
	"strconv"
	"time"
)

const (
	// refusedEvery is how often refusing the same caller the same thing is an event. Programs
	// try again and again, and so do people who look for a way in.
	refusedEvery = time.Minute
	maxRefusals  = 10_000
)

// refusal is one that was recorded, and how often it happened again since.
type refusal struct {
	event Event
	again int
}

// refuse records the first refusal at once, and the others together. about builds the event,
// which costs something, and says whether there is one.
func refuse(ctx context.Context, tenantID, what string, about func() (Event, bool)) {
	c, on := from(ctx)
	if !on || !c.log.recorder.Wants(tenantID) {
		return
	}
	l, key := c.log, tenantID+"\x00"+c.who()+"\x00"+what
	l.mu.Lock()
	if len(l.refusals) >= maxRefusals && l.refusals[key] == nil {
		key = tenantID // too many at once to tell them apart
	}
	r := l.refusals[key]
	if r != nil {
		r.again++
	} else {
		l.refusals[key] = &refusal{}
	}
	l.mu.Unlock()
	if r != nil {
		return
	}

	e, ok := about()
	if ok {
		e.TenantID, e.Outcome = tenantID, Refused
		e, ok = c.complete(ctx, e)
	}
	if !ok {
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.refusals, key)
		return
	}
	l.note(ctx, []Event{e})
	l.mu.Lock()
	defer l.mu.Unlock()
	if r = l.refusals[key]; r != nil {
		r.event = e
		time.AfterFunc(refusedEvery, func() { l.refusedAgain(key, r) })
	}
}

// refusedAgain records what was refused since the last event, for as long as it goes on.
func (l *Log) refusedAgain(key string, r *refusal) {
	l.mu.Lock()
	e, again := r.event, r.again
	if r.again = 0; again == 0 {
		delete(l.refusals, key)
	}
	l.mu.Unlock()
	if again == 0 {
		return
	}
	details := Details{"times": strconv.Itoa(again)}
	for name, value := range e.Details {
		details[name] = value
	}
	e.ID, e.Time, e.Details = newID(), time.Now().UTC(), details
	l.note(context.Background(), []Event{e})
	time.AfterFunc(refusedEvery, func() { l.refusedAgain(key, r) })
}

// RefuseAdmin records that somebody may not do something that takes a permission. what is the
// name of the query or mutation.
func RefuseAdmin(ctx context.Context, what string, reason error) {
	if c, on := from(ctx); on {
		refuse(ctx, c.tenantID, what, func() (Event, bool) {
			return Event{Action: AdminRefused, Item: adminParty(what), Reason: reason.Error()}, true
		})
	}
}

// RefuseToken records that a token doesn't work. tenantID and the parties are whose it was,
// or empty if there is no such token. That is for whoever runs the server then.
func RefuseToken(ctx context.Context, tenantID string, actor, credential Party, reason string) {
	if tenantID == "" {
		tenantID = Native
	}
	refuse(ctx, tenantID, "token "+credential.Type+credential.ID, func() (Event, bool) {
		return Event{Action: TokenRefused, Actor: actor, Credential: credential, Item: credential, Reason: reason}, true
	})
}
