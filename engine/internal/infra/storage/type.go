package storage

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"platrium/internal/framework/form"
)

// Type is a kind of storage, such as an attached disk. It describes itself: what an
// administrator has to fill in, and which steps set a backend up and undo that. Nothing
// else in the server or the web app knows a type, so a new one needs no change there.
//
// Describe makes one.
type Type struct {
	About
	Fields []form.Field
	Steps  []Step
	undo   []Undo

	do      []func(context.Context, *Work[map[string]string]) error
	entered []func(context.Context, *Work[map[string]string]) error
	open    func(context.Context, On[map[string]string]) (Backend, error)
	check   func(context.Context, On[map[string]string]) error
	tryKeys func(context.Context, On[map[string]string]) error
	stays   func(On[map[string]string]) []string
	// reported is nil if the type takes no webhook.
	reported func(On[map[string]string], []byte) ([]string, error)
}

// About is what a type says about itself.
type About struct {
	// Name is stored, and is the first part of the name of the event queue.
	Name, Title, Description string
	// UploadsLast is how long something may still arrive that nobody but the storage
	// knows about: the time that an upload URL works. It is 0 if the server receives
	// uploads itself.
	UploadsLast time.Duration
	// Before is what to do before the settings can be filled in, and BeforeByHand the
	// same for somebody who does the setup by hand. A setting in braces in the Code, such
	// as {bucket}, stands for what is filled in there.
	Before, BeforeByHand []Instruction
	// NeedsHand says that the server can't do everything at the provider, so there is no
	// choice who does. Its steps return ErrByHand where an administrator has to help.
	NeedsHand bool
}

// Driver is a kind of storage whose settings are an S, which form.Of describes. That it
// is an interface makes sure that no type forgets a part of it.
type Driver[S any] interface {
	About() About
	// Setup returns the steps that make a backend ready.
	Setup() []StepOf[S]
	// Teardown says how to undo what Setup made. A type that leaves nothing behind
	// returns NothingToUndo.
	Teardown() Teardown[S]
	// Open returns a backend that was set up. It is called again whenever its settings
	// change.
	Open(context.Context, On[S]) (Backend, error)
	// Check returns why a backend can't be reached right now. It is called every minute or
	// so.
	Check(context.Context, On[S]) error
}

// KeyTrier is a Driver whose settings have keys, which can be replaced later.
type KeyTrier[S any] interface {
	// TryKeys returns why a backend that was set up wouldn't work with these settings. It
	// does everything that the backend does.
	TryKeys(context.Context, On[S]) error
}

// Webhook is a Driver whose storage reports what arrived in requests to this server. The
// server puts that in a queue of its own, which the backend reads with ReadReported.
type Webhook[S any] interface {
	// Reported returns the paths of the objects that a request says were stored in the
	// backend. The secrets in the settings are left out.
	Reported(on On[S], body []byte) ([]string, error)
}

// On is the backend that something is done for.
type On[S any] struct {
	ID       string
	Settings S
	// Results is what the steps so far produced, by name.
	Results map[string]string
	ByHand  bool
}

// ErrFull says that a chunk could not be stored because there is no room for it.
var ErrFull = errors.New("the storage of this server is full")

// Step is one thing to do before a backend can be used.
type Step struct {
	ID, Title string
	// Warnings is what an administrator has to know from then on, such as what they
	// must not delete.
	Warnings []string
	// Enter is what somebody types in who did the step by hand. It becomes results of the
	// step, except for secrets, which only Entered gets.
	Enter []form.Field
	// Webhook says that the storage gets the address and a token of the webhook in this
	// step. Where {token} is in the instructions, that token belongs.
	Webhook bool

	// byHand is nil if the step changes nothing at the provider. Such a step, a check
	// for example, always runs.
	byHand func(On[map[string]string]) []Instruction
}

// ByHand says whether an administrator can do the step.
func (s Step) ByHand() bool { return s.byHand != nil }

// StepOf is a Step of a type whose settings are an S.
type StepOf[S any] struct {
	Step
	// Do does the work. It may be called any number of times, so it first looks whether
	// there is still something to do. An error is shown to the administrator, who can
	// try again. After a Wait it is called again once a test object arrived. ErrByHand has
	// the administrator do it.
	Do func(context.Context, *Work[S]) error
	// ByHand says how to do the same at the provider. The secrets in the settings are
	// left out. It is nil if the step changes nothing there.
	ByHand func(On[S]) []Instruction
	// Entered checks and uses what was typed in, which is Work.Entered. It may be nil. An
	// error goes back to whoever typed it.
	Entered func(context.Context, *Work[S]) error
}

// ErrByHand is what a step returns that needs an administrator, as ByHand says how.
var ErrByHand = errors.New("an administrator has to do this")

// Instruction is something to do by hand. Code is there to be copied, if there is any.
type Instruction struct {
	Text, Code string
	// For names the product that it is for, or is empty if it is for all of them.
	For string
}

// Teardown says how to undo a setup.
type Teardown[S any] struct {
	Steps []UndoOf[S]
	// Stays names what an administrator has to take care of afterwards, because we never
	// touch it. It may be nil.
	Stays func(On[S]) []string
}

// NothingToUndo is the Teardown of a type whose setup leaves nothing behind.
func NothingToUndo[S any]() Teardown[S] { return Teardown[S]{} }

// Undo is a step that takes back what a step of the setup made.
type Undo struct {
	ID, Title string
	// Undoes is the ID of that step. If it never ran, or was done by hand, there is
	// nothing to undo.
	Undoes string

	do     func(context.Context, On[map[string]string]) error
	leaves func(On[map[string]string]) string
}

// UndoOf is an Undo of a type whose settings are an S.
type UndoOf[S any] struct {
	Undo
	// Do does the work. It may be called any number of times, and it is fine if there is
	// nothing left to do.
	Do func(context.Context, On[S]) error
	// Leaves names what stays behind if this can't be done.
	Leaves func(On[S]) string
}

// Work is what a step works on.
type Work[S any] struct {
	On[S]
	// Attempt counts from 1.
	Attempt int
	// Entered is what was typed in, for StepOf.Entered.
	Entered map[string]string

	own      map[string]string
	arrived  []string
	warnings *[]string
}

// Set keeps a result for this step, should it run again, and for all later ones. It
// must not be a secret.
func (w *Work[S]) Set(name, value string) { w.Results[name], w.own[name] = value, value }

// Warn tells the administrator about something that isn't right, but doesn't stop the
// setup.
func (w *Work[S]) Warn(text string) { *w.warnings = append(*w.warnings, text) }

// Arrived says whether storage reported a test object, which TestPath names.
func (w *Work[S]) Arrived(path string) bool { return slices.Contains(w.arrived, path) }

// Wait is what a step returns to go on once storage reported a test object. Nothing
// runs meanwhile.
type Wait struct {
	For    string // what it waits for, as a sentence
	AtMost time.Duration
	// Otherwise is what went wrong if nothing came, as a sentence.
	Otherwise string
}

func (w Wait) Error() string { return w.For }

var validTypeName = regexp.MustCompile(`^[a-z][a-z0-9]{0,11}$`)

// Describe returns the type for a driver. It panics if that makes no sense, which is as
// soon as the engine starts.
func Describe[S any](d Driver[S]) Type {
	t := Type{About: d.About(), Fields: form.Of[S](), open: func(ctx context.Context, on On[map[string]string]) (Backend, error) {
		return d.Open(ctx, typed[S](on))
	}, check: func(ctx context.Context, on On[map[string]string]) error {
		return d.Check(ctx, typed[S](on))
	}}
	bad := func(format string, args ...any) {
		panic("storage type " + t.Name + ": " + fmt.Sprintf(format, args...))
	}
	if !validTypeName.MatchString(t.Name) {
		bad("the name must be up to 12 lowercase letters and digits, because it names queues")
	}
	if trier, ok := d.(KeyTrier[S]); ok {
		t.tryKeys = func(ctx context.Context, on On[map[string]string]) error { return trier.TryKeys(ctx, typed[S](on)) }
	}
	if (t.tryKeys != nil) != (len(form.Keys(t.Fields)) > 0) {
		bad("it must be a KeyTrier if its settings have keys, and only then")
	}

	if hook, ok := d.(Webhook[S]); ok {
		t.reported = func(on On[map[string]string], body []byte) ([]string, error) {
			return hook.Reported(typed[S](on), body)
		}
	}

	known := map[string]bool{}
	for _, s := range d.Setup() {
		switch {
		case s.ID == "" || known[s.ID] || s.Title == "" || s.Do == nil:
			bad("every step needs an ID of its own, a title and a function, and %q doesn't", s.ID)
		case s.ByHand == nil && (s.Enter != nil || s.Entered != nil):
			bad("nobody can enter anything in the step %q, because it isn't done by hand", s.ID)
		case s.Entered == nil && slices.ContainsFunc(s.Enter, func(f form.Field) bool { return f.Kind == form.Secret }):
			bad("the step %q asks for a secret, and does nothing with it", s.ID)
		}
		known[s.ID] = true
		step := s.Step
		if s.ByHand != nil {
			step.byHand = func(on On[map[string]string]) []Instruction { return s.ByHand(typed[S](on)) }
		}
		t.Steps = append(t.Steps, step)
		t.do = append(t.do, work(s.Do))
		t.entered = append(t.entered, work(s.Entered))
	}

	if (t.reported != nil) != slices.ContainsFunc(t.Steps, func(s Step) bool { return s.Webhook }) {
		bad("it must be a Webhook if a step sets one up, and only then")
	}

	down := d.Teardown()
	if down.Stays != nil {
		t.stays = func(on On[map[string]string]) []string { return down.Stays(typed[S](on)) }
	}
	undone := map[string]bool{}
	for _, u := range down.Steps {
		if u.ID == "" || undone[u.ID] || u.Title == "" || !known[u.Undoes] || u.Do == nil || u.Leaves == nil {
			bad("every step of the teardown needs an ID of its own, a title, a step that it undoes, and its functions, and %q doesn't", u.ID)
		}
		undone[u.ID] = true
		undo := u.Undo
		undo.do = func(ctx context.Context, on On[map[string]string]) error { return u.Do(ctx, typed[S](on)) }
		undo.leaves = func(on On[map[string]string]) string { return u.Leaves(typed[S](on)) }
		t.undo = append(t.undo, undo)
	}
	return t
}

func work[S any](do func(context.Context, *Work[S]) error) func(context.Context, *Work[map[string]string]) error {
	if do == nil {
		return nil
	}
	return func(ctx context.Context, w *Work[map[string]string]) error {
		// The maps are the same, so what the step sets ends up in w.
		return do(ctx, &Work[S]{On: typed[S](w.On), Attempt: w.Attempt, Entered: w.Entered, own: w.own, arrived: w.arrived, warnings: w.warnings})
	}
}

// ByHand says whether an administrator can choose to do a part of the setup at the
// provider.
func (t Type) ByHand() bool {
	return !t.NeedsHand && slices.ContainsFunc(t.Steps, func(s Step) bool { return s.byHand != nil })
}

// typed puts settings into their struct.
func typed[S any](on On[map[string]string]) On[S] {
	return On[S]{ID: on.ID, Settings: form.Into[S](on.Settings), Results: on.Results, ByHand: on.ByHand}
}

// secretsIn returns the values that nobody may see.
func secretsIn(fields []form.Field, values map[string]string) []string {
	_, secret := form.Split(fields, values)
	var out []string
	for _, v := range secret {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return out
}
