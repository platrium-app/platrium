package audit_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"platrium/internal/audit"
	"platrium/internal/audit/audittest"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/db/ent"
)

var ada = audit.User("u1", "ada@example.com")

func TestEveryActionHasALineAndAGoodName(t *testing.T) {
	for _, a := range audit.Actions() {
		if (audit.Event{Action: a, Item: audit.Party{ID: "x"}}).Line() == "Somebody " || !strings.Contains(string(a), ".") || strings.ToLower(string(a)) != string(a) {
			t.Errorf("%q: %q", a, (audit.Event{Action: a}).Line())
		}
	}
}

func TestWithoutALogNothingHappens(t *testing.T) {
	ctx := audit.As((*audit.Log)(nil).Background(t.Context()), "t", ada, audit.Party{})
	if audit.New(nil) != nil || audit.Wanted(ctx, "t") {
		t.Error("somebody wants events")
	}
	audit.Note(ctx, audit.Event{Action: audit.SignIn})
	ran := false
	if err := audit.Around(ctx, audit.Event{Action: audit.JobRequested}, func() error { ran = true; return nil }); err != nil || !ran {
		t.Error(err, ran)
	}
}

func TestAnEventKnowsTheRequest(t *testing.T) {
	r := &audittest.Recorder{}
	ctx := audit.As(audittest.Context(t, r), "t", ada, audit.Party{Type: "app", ID: "k", Name: "backup"})
	d := audit.Details{}
	d.Change("role", "MEMBER", "ADMIN")
	d.Change("name", "Ada", "Ada")
	audit.Note(ctx, audit.Event{Action: audit.UserRoleChanged, Item: audit.User("u2", strings.Repeat("ü", 2000)), Details: d})
	e := r.Take()[0]
	if e.ID == "" || e.Time.IsZero() || e.TenantID != "t" || e.Outcome != audit.OK || e.Actor != ada || e.Credential.Name != "backup" ||
		e.Address != audittest.Address || e.Client != "a test" {
		t.Errorf("%+v", e)
	}
	if len(e.Item.Name) > 1100 || len(e.Details) != 2 || e.Details["role.old"] != "MEMBER" || e.Details["role.new"] != "ADMIN" {
		t.Errorf("%+v", e)
	}
}

func TestAChangeAndItsEventBelongTogether(t *testing.T) {
	d, r := dbtest.New(t), &audittest.Recorder{}
	ctx := audit.As(audittest.Context(t, r), "t", ada, audit.Party{})
	add := func(alias string, end error) error {
		return d.WithTx(ctx, func(tx *ent.Tx) error {
			audit.InTx(ctx, tx, audit.Event{Action: audit.TenantCreated})
			if err := tx.Tenant.Create().SetAlias(alias).SetName(alias).Exec(ctx); err != nil {
				return err
			}
			return end
		})
	}
	if err := add("one", nil); err != nil || len(r.Take()) != 1 {
		t.Fatal("a change:", err)
	}
	if err := add("two", errors.New("no")); err == nil || len(r.Take()) != 0 {
		t.Error("a change that was given up:", err)
	}
	full := errors.New("full")
	r.Fail(full)
	if err := add("three", nil); !errors.Is(err, full) {
		t.Error("a change that can't be recorded:", err)
	}
	r.Fail(nil)
	// This also shows that the transaction is over.
	if n := d.Tenant.Query().CountX(context.Background()); n != 1 {
		t.Errorf("%d changes were made", n)
	}
}

func TestAFailedCommitIsRecordedToo(t *testing.T) {
	d, r := dbtest.New(t), &audittest.Recorder{}
	ctx := audit.As(audittest.Context(t, r), "t", ada, audit.Party{})
	broken := errors.New("broken")
	err := d.WithTx(ctx, func(tx *ent.Tx) error {
		audit.InTx(ctx, tx, audit.Event{Action: audit.TenantCreated})
		tx.OnCommit(func(ent.Committer) ent.Committer {
			return ent.CommitFunc(func(context.Context, *ent.Tx) error { return broken })
		})
		return nil
	})
	events := r.Take()
	if !errors.Is(err, broken) {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].ID != events[1].ID || events[0].Outcome != audit.OK || events[1].Outcome != audit.Failed {
		t.Errorf("%+v", events)
	}
}

func TestAroundRecordsTheStartAndTheEnd(t *testing.T) {
	r := &audittest.Recorder{}
	ctx := audit.As(audittest.Context(t, r), "t", ada, audit.Party{})
	outcomes := func() (out []audit.Outcome) {
		for _, e := range r.Take() {
			out = append(out, e.Outcome)
		}
		return out
	}
	if err := audit.Around(ctx, audit.Event{Action: audit.QueueRemoved}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := outcomes(); !slices.Equal(got, []audit.Outcome{audit.Started, audit.OK}) {
		t.Error(got)
	}
	broken := errors.New("broken")
	if err := audit.Around(ctx, audit.Event{Action: audit.QueueRemoved}, func() error { return broken }); !errors.Is(err, broken) {
		t.Fatal(err)
	}
	if got := outcomes(); !slices.Equal(got, []audit.Outcome{audit.Started, audit.Failed}) {
		t.Error(got)
	}
	r.Fail(broken)
	if err := audit.Around(ctx, audit.Event{Action: audit.QueueRemoved}, func() error { t.Error("it was done"); return nil }); !errors.Is(err, broken) {
		t.Error(err)
	}
}

func TestViewingTheSameIsOneEvent(t *testing.T) {
	r := &audittest.Recorder{}
	ctx := audittest.Context(t, r)
	one, two := audit.As(ctx, "t", ada, audit.Party{ID: "1"}), audit.As(ctx, "t", ada, audit.Party{ID: "2"})
	for range 3 {
		audit.Viewed(one, "adminUsers")
		audit.Viewed(two, "adminUsers")
		audit.Viewed(two, "workerQueues")
	}
	if got := r.Take(); len(got) != 3 {
		t.Errorf("%d events", len(got))
	}
}

func TestLines(t *testing.T) {
	plans := audit.Party{Type: "file", ID: "f", Name: "Plans"}
	for want, e := range map[string]audit.Event{
		"ada@example.com opened “Plans”":                              {Action: audit.FileOpened, Actor: ada, Item: plans},
		"A visitor opened “Plans”":                                    {Action: audit.FileOpened, Actor: audit.Party{Type: "visitor"}, Item: plans},
		"Platrium deleted 3 old versions of “Plans”":                  {Action: audit.VersionsThinned, Actor: audit.System, Item: plans, Details: audit.Details{"versions": "3"}},
		"Refused: ada@example.com tried to use “f”":                   {Action: audit.ItemRefused, Actor: ada, Item: audit.Party{ID: "f"}, Outcome: audit.Refused},
		"Failed: ada@example.com renamed “Old” to “{item}”":           {Action: audit.ItemRenamed, Actor: ada, Outcome: audit.Failed, Details: audit.Details{"name.old": "Old", "name.new": "{item}"}},
		"Started: ada@example.com started the background job chunkgc": {Action: audit.JobRequested, Actor: ada, Outcome: audit.Started, Item: audit.Party{Name: "chunkgc"}},
	} {
		if got := e.Line(); got != want {
			t.Errorf("%q, not %q", got, want)
		}
	}
}

// Somebody who tries again and again is told of at once, and then once a minute.
func TestRefusalsDontFloodTheLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &audittest.Recorder{}
		ctx := audittest.Context(t, r)
		eve, bob := audit.As(ctx, "t", ada, audit.Party{ID: "1"}), audit.As(ctx, "t", audit.User("u2", "bob@example.com"), audit.Party{ID: "2"})
		no := errors.New("no")
		times := func() (out []string) {
			for _, e := range r.Take() {
				if out = append(out, e.Details["times"]); e.Outcome != audit.Refused || e.Reason != "no" {
					t.Errorf("%+v", e)
				}
			}
			return out
		}
		for range 100 {
			audit.RefuseAdmin(eve, "adminUsers", no)
		}
		audit.RefuseAdmin(eve, "tenants", no)
		audit.RefuseAdmin(bob, "adminUsers", no)
		if got := times(); !slices.Equal(got, []string{"", "", ""}) {
			t.Errorf("at once: %q", got)
		}
		time.Sleep(61 * time.Second)
		if got := times(); !slices.Equal(got, []string{"99"}) {
			t.Errorf("after a minute: %q", got)
		}
		time.Sleep(5 * time.Minute)
		audit.RefuseAdmin(eve, "adminUsers", no)
		if got := times(); !slices.Equal(got, []string{""}) {
			t.Errorf("much later: %q", got)
		}
		time.Sleep(5 * time.Minute) // nothing is left waiting
	})
}

// A token that nobody knows is for whoever runs the server. One that ended is for its organization.
func TestRefusedTokens(t *testing.T) {
	r := &audittest.Recorder{}
	ctx := audittest.Context(t, r)
	audit.RefuseToken(ctx, "", audit.Party{}, audit.Party{}, "there is no such token")
	audit.RefuseToken(ctx, "t", ada, audit.Party{Type: "app", ID: "k", Name: "backup"}, "it ended")
	e := r.Take()
	if len(e) != 2 || e[0].TenantID != audit.Native || e[0].Actor.Type != "visitor" || e[1].TenantID != "t" || e[1].Actor != ada || e[1].Credential.Name != "backup" {
		t.Errorf("%+v", e)
	}
}
