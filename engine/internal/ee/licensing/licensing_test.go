package licensing_test

import (
	"errors"
	"testing"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/ee/licensing"
	"platrium/internal/ee/licensing/licensekey"
	"platrium/internal/ee/licensing/licensingtest"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/secrets"
)

type env struct {
	*testing.T
	db      *db.DB
	license *licensing.License
	clock   time.Time
	tenant  string
	idp     string
}

func newEnv(t *testing.T) *env {
	e := &env{T: t, db: dbtest.New(t), clock: time.Now().Truncate(time.Second).Add(123456789)} // Linux has such clocks
	e.tenant = e.db.Tenant.Create().SetAlias("home").SetName("Home").SaveX(t.Context()).ID
	e.idp = e.db.IdpProvider.Create().SetTenantID(e.tenant).SetType("LOCAL").SetName("x").SaveX(t.Context()).ID
	e.license = e.server("installation", "key")
	return e
}

// server is one of a cluster, or of another one.
func (e *env) server(installation, key string) *licensing.License {
	l := licensing.New(e.db, secrets.New(key), installation)
	l.SetClock(func() time.Time { return e.clock })
	return l
}

func (e *env) join(names ...string) {
	for _, name := range names {
		e.db.User.Create().SetTenantID(e.tenant).SetIdpID(e.idp).SetExternalID(name).SetEmail(name + "@example.com").SetDisplayName(name).SetRole("MEMBER").ExecX(e.Context())
	}
}

func (e *env) request() string {
	e.Helper()
	text, err := e.license.Request(e.Context())
	if err != nil {
		e.Fatal(err)
	}
	return text
}

func (e *env) install(change func(*licensekey.License)) string {
	e.Helper()
	text := licensingtest.Issue(e, e.request(), change)
	if err := e.license.Install(e.Context(), text); err != nil {
		e.Fatal(err)
	}
	return text
}

// is checks the state, and that features can be set up in the states that allow it.
func (e *env) is(l *licensing.License, want licensing.State) *licensing.Status {
	e.Helper()
	s, err := l.Status(e.Context())
	if err != nil {
		e.Fatal(err)
	}
	if s.State != want {
		e.Errorf("the state is %s (%s), not %s", s.State, s.Problem, want)
	}
	err = l.Require(e.Context(), licensing.SAML)
	if allowed := want == licensing.Active || want == licensing.Ending; allowed != (err == nil) || !allowed && (!errors.Is(err, licensing.ErrRequired) || !errors.Is(err, apperr.ErrForbidden)) {
		e.Errorf("%s: a feature is refused with %v", want, err)
	}
	return s
}

const day = 24 * time.Hour

func TestFromNothingToTheEnd(t *testing.T) {
	e := newEnv(t)
	e.is(e.license, licensing.None)
	e.request()
	e.is(e.license, licensing.None)

	e.install(nil) // a year, and 14 days
	e.is(e.license, licensing.Active)
	e.is(e.server("installation", "key"), licensing.Active) // all servers of a cluster
	e.clock = e.clock.AddDate(1, 0, 1)
	e.is(e.license, licensing.Ending)
	e.clock = e.clock.Add(14 * day)
	e.is(e.license, licensing.Ended)
}

func TestTrial(t *testing.T) {
	e := newEnv(t)
	e.install(func(l *licensekey.License) {
		l.Trial, l.PaidUntil = true, l.IssuedAt.Add(30*day)
		l.EndsAt = l.PaidUntil
	})
	e.clock = e.clock.Add(29 * day)
	e.is(e.license, licensing.Active)
	e.clock = e.clock.Add(2 * day)
	e.is(e.license, licensing.Ended)
	// They subscribe after all. The clock of the license is the real one.
	e.install(nil)
	e.is(e.license, licensing.Active)
}

func TestMoreUsersThanAllowed(t *testing.T) {
	e, two, three := newEnv(t), 2, 3
	allow := func(n *int) {
		e.install(func(l *licensekey.License) { l.Billing, l.Users = licensekey.Fixed, n })
	}
	allow(&two)
	e.join("ada", "bo")
	if s := e.is(e.license, licensing.Active); s.LocksAt != nil {
		t.Error("two of two are too many")
	}
	e.join("cy")
	first := e.is(e.license, licensing.Active)
	if first.Users != 3 || first.LocksAt == nil || first.LocksAt.Sub(e.clock).Round(time.Millisecond) != 30*day {
		t.Errorf("three of two: %+v", first)
	}
	e.clock = e.clock.Add(29 * day)
	if s := e.is(e.license, licensing.Active); !s.LocksAt.Equal(*first.LocksAt) {
		t.Errorf("it moved to %s", s.LocksAt)
	}
	e.clock = e.clock.Add(2 * day)
	e.is(e.license, licensing.OverLimit)

	allow(&three) // they add users
	if s := e.is(e.license, licensing.Active); s.LocksAt != nil {
		t.Error("three of three are too many")
	}
	e.join("di")
	e.is(e.license, licensing.Active) // the time begins again
	e.db.User.Update().SetDisabledAt(e.clock).ExecX(t.Context())
	if s := e.is(e.license, licensing.Active); s.Users != 0 || s.LocksAt != nil {
		t.Errorf("disabled users count: %+v", s)
	}
}

func TestOnlyForThisInstallation(t *testing.T) {
	e := newEnv(t)
	text := e.install(nil)
	e.is(e.server("another", "key"), licensing.Invalid)
	e.is(e.server("installation", "another key"), licensing.Invalid)

	t.Run("elsewhere", func(t *testing.T) { // with a database of its own
		other := newEnv(t)
		if err := other.license.Install(t.Context(), text); !errors.Is(err, apperr.ErrInvalid) {
			t.Errorf("before it has a key: %v", err)
		}
		other.request()
		if err := other.license.Install(t.Context(), text); !errors.Is(err, apperr.ErrInvalid) {
			t.Errorf("with the same ID and another key: %v", err)
		}
		other.is(other.license, licensing.None)
	})
}

func TestChangedInTheDatabase(t *testing.T) {
	e := newEnv(t)
	text := e.install(nil)
	e.db.License.Update().SetText(text[:40] + "A" + text[41:]).ExecX(t.Context())
	if s := e.is(e.license, licensing.Invalid); s.Problem == "" || s.License != nil {
		t.Errorf("it says %+v", s)
	}
	e.install(nil)
	e.is(e.license, licensing.Active)
}

func TestRefusesALicenseThatEnded(t *testing.T) {
	e := newEnv(t)
	e.install(nil)
	old := licensingtest.Issue(t, e.request(), func(l *licensekey.License) { l.EndsAt = e.clock.Add(-day) })
	if err := e.license.Install(t.Context(), old); !errors.Is(err, apperr.ErrInvalid) {
		t.Errorf("it took it: %v", err)
	}
	e.is(e.license, licensing.Active) // the one from before
}

func TestAPlanThatNobodyKnows(t *testing.T) {
	e := newEnv(t)
	e.install(func(l *licensekey.License) { l.Plan = "home" })
	if err := e.license.Require(t.Context(), licensing.SAML); !errors.Is(err, licensing.ErrRequired) {
		t.Errorf("it allows everything: %v", err)
	}
}
