package storage

import (
	"context"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"platrium/internal/apperr"
)

// Type is a kind of storage, such as an attached disk. It describes itself: what an
// administrator has to fill in, and which steps set a backend up. Nothing else in the
// server or the web app knows a type, so a new one needs no change there.
//
// Describe makes one.
type Type struct {
	// Name is stored, and is the first part of the name of the event queue.
	Name, Title, Description string
	// StoresNothing says that new files can't go to a backend of this type.
	StoresNothing bool
	Fields        []Field
	Steps         []Step

	fits  func(values map[string]string) error
	do    []func(context.Context, *Work[map[string]string]) error
	open  func(context.Context, On[map[string]string]) (Backend, error)
	check func(context.Context, On[map[string]string]) error
	// removed may be nil.
	removed func(context.Context, On[map[string]string]) error
}

// Description is a Type whose settings are an S: a struct of strings. Each field has
// tags that say how to ask for it:
//
//	Key string `json:"key" label:"Access key" help:"Where to find it." kind:"secret"`
//
// kind is text if there is none, or secret or choice. A choice has choices:"a=The
// first,b=Another", of which the first is chosen at the start. example shows what a
// value looks like. A field is required unless its json tag has omitempty.
type Description[S any] struct {
	Name, Title, Description string
	StoresNothing            bool
	Steps                    []StepOf[S]
	// Open returns a backend that was set up. It is called again whenever its settings
	// change.
	Open func(context.Context, On[S]) (Backend, error)
	// Check returns why a backend can't be reached right now. It is called every
	// minute or so.
	Check func(context.Context, On[S]) error
	// Removed cleans up after a backend that was removed. It is nil if there is nothing
	// to do.
	Removed func(context.Context, On[S]) error
}

// On is the backend that something is done for.
type On[S any] struct {
	ID       string
	Settings S
	// Results is what the steps so far produced, by name.
	Results map[string]string
}

// Step is one thing to do before a backend can be used.
type Step struct {
	ID, Title string
	// Warnings is what an administrator has to know from then on, such as what they
	// must not delete.
	Warnings []string
	// Enter is what somebody types in who did the step by hand: results of the step.
	Enter []Field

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
	// try again. After a Wait it is called again once a test object arrived.
	Do func(context.Context, *Work[S]) error
	// ByHand says how to do the same at the provider. The secrets in the settings are
	// left out. It is nil if the step changes nothing there.
	ByHand func(On[S]) []Instruction
}

// Instruction is something to do by hand. Code is there to be copied, if there is any.
type Instruction struct{ Text, Code string }

// Work is what a step works on.
type Work[S any] struct {
	On[S]
	// Attempt counts from 1 since the settings changed.
	Attempt int

	own     map[string]string
	arrived []string
}

// Set keeps a result for this step, should it run again, and for all later ones. It
// must not be a secret.
func (w *Work[S]) Set(name, value string) { w.Results[name], w.own[name] = value, value }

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

// FieldKind is how to ask for a value.
type FieldKind string

const (
	FieldText FieldKind = "TEXT"
	// FieldSecret is a value that nobody gets to see again.
	FieldSecret FieldKind = "SECRET"
	FieldChoice FieldKind = "CHOICE"
)

// Field describes a value that an administrator fills in.
type Field struct {
	Name, Label, Help string
	Kind              FieldKind
	Required          bool
	Example           string
	Choices           []Choice
}

// Choice is one of the values that a field can have.
type Choice struct{ Value, Label string }

var validTypeName = regexp.MustCompile(`^[a-z][a-z0-9]{0,10}$`)

// maxValue is how many bytes a value may have.
const maxValue = 4096

// Describe returns the type for a description. It panics if that makes no sense, which
// is as soon as the engine starts.
func Describe[S any](d Description[S]) Type {
	bad := func(format string, args ...any) {
		panic("storage type " + d.Name + ": " + fmt.Sprintf(format, args...))
	}
	if !validTypeName.MatchString(d.Name) {
		bad("the name must be up to 11 lowercase letters and digits, because it names queues")
	}
	if d.Open == nil || d.Check == nil {
		bad("it needs Open and Check")
	}
	fields, err := describeFields(reflect.TypeFor[S]())
	if err != nil {
		bad("%v", err)
	}
	t := Type{
		Name: d.Name, Title: d.Title, Description: d.Description, StoresNothing: d.StoresNothing, Fields: fields,
		fits:  func(values map[string]string) error { return checkValues(fields, values) },
		open:  func(ctx context.Context, on On[map[string]string]) (Backend, error) { return d.Open(ctx, typed[S](on)) },
		check: func(ctx context.Context, on On[map[string]string]) error { return d.Check(ctx, typed[S](on)) },
	}
	if d.Removed != nil {
		t.removed = func(ctx context.Context, on On[map[string]string]) error { return d.Removed(ctx, typed[S](on)) }
	}
	known := map[string]bool{}
	for _, s := range d.Steps {
		switch {
		case s.ID == "" || known[s.ID] || s.Title == "" || s.Do == nil:
			bad("every step needs an ID of its own, a title and a function, and %q doesn't", s.ID)
		case s.ByHand == nil && s.Enter != nil:
			bad("nobody can enter anything in the step %q, because it isn't done by hand", s.ID)
		case slices.ContainsFunc(s.Enter, func(f Field) bool { return f.Kind == FieldSecret }):
			bad("the step %q asks for a secret, which only a setting can be", s.ID)
		}
		known[s.ID] = true
		step := s.Step
		if s.ByHand != nil {
			step.byHand = func(on On[map[string]string]) []Instruction { return s.ByHand(typed[S](on)) }
		}
		t.Steps = append(t.Steps, step)
		t.do = append(t.do, func(ctx context.Context, w *Work[map[string]string]) error {
			// The maps are the same, so what the step sets ends up in w.
			return s.Do(ctx, &Work[S]{On: typed[S](w.On), Attempt: w.Attempt, own: w.own, arrived: w.arrived})
		})
	}
	return t
}

// ByHand says whether somebody can do a part of the setup at the provider.
func (t Type) ByHand() bool {
	return slices.ContainsFunc(t.Steps, func(s Step) bool { return s.byHand != nil })
}

// withoutSecrets returns only the values that may be shown.
func (t Type) withoutSecrets(values map[string]string) map[string]string {
	shown, _ := t.split(values)
	return shown
}

// split separates the secrets from the other values.
func (t Type) split(values map[string]string) (shown, secret map[string]string) {
	shown, secret = map[string]string{}, map[string]string{}
	for _, f := range t.Fields {
		value, ok := values[f.Name]
		switch {
		case !ok || value == "":
		case f.Kind == FieldSecret:
			secret[f.Name] = value
		default:
			shown[f.Name] = value
		}
	}
	return shown, secret
}

func describeFields(t reflect.Type) ([]Field, error) {
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("its settings are a %s and not a struct", t.Kind())
	}
	fields := make([]Field, t.NumField())
	for i := range fields {
		s := t.Field(i)
		name, options, _ := strings.Cut(s.Tag.Get("json"), ",")
		f := Field{
			Name: name, Label: s.Tag.Get("label"), Help: s.Tag.Get("help"), Example: s.Tag.Get("example"),
			Kind: FieldKind(strings.ToUpper(s.Tag.Get("kind"))), Required: !strings.Contains(options, "omitempty"),
		}
		if f.Kind == "" {
			f.Kind = FieldText
		}
		if all := s.Tag.Get("choices"); all != "" {
			for c := range strings.SplitSeq(all, ",") {
				value, label, _ := strings.Cut(c, "=")
				f.Choices = append(f.Choices, Choice{value, label})
			}
		}
		switch {
		case s.Type.Kind() != reflect.String || !s.IsExported():
			return nil, fmt.Errorf("the setting %s must be an exported string", s.Name)
		case name == "" || name == "-" || f.Label == "" || f.Help == "":
			return nil, fmt.Errorf("the setting %s needs the tags json, label and help", s.Name)
		case !slices.Contains([]FieldKind{FieldText, FieldSecret, FieldChoice}, f.Kind):
			return nil, fmt.Errorf("the setting %s has an unknown kind", s.Name)
		case (f.Kind == FieldChoice) != (len(f.Choices) > 0):
			return nil, fmt.Errorf("the setting %s must have choices if it is a choice, and only then", s.Name)
		}
		fields[i] = f
	}
	return fields, nil
}

// checkValues returns apperr.ErrInvalid if somebody filled the fields in wrongly.
func checkValues(fields []Field, values map[string]string) error {
	known := map[string]bool{}
	for _, f := range fields {
		known[f.Name] = true
		value := values[f.Name]
		switch {
		case value == "" && f.Required:
			return fmt.Errorf("%w: %s is missing", apperr.ErrInvalid, f.Label)
		case value == "":
		case len(value) > maxValue || !utf8.ValidString(value) || strings.ContainsRune(value, 0):
			return fmt.Errorf("%w: %s must be text of at most %d bytes", apperr.ErrInvalid, f.Label, maxValue)
		case f.Kind == FieldChoice && !slices.ContainsFunc(f.Choices, func(c Choice) bool { return c.Value == value }):
			return fmt.Errorf("%w: %s can't be that", apperr.ErrInvalid, f.Label)
		}
	}
	for name := range values {
		if !known[name] {
			return fmt.Errorf("%w: there is no field %q", apperr.ErrInvalid, name)
		}
	}
	return nil
}

// typed puts settings into their struct, whose fields are all strings.
func typed[S any](on On[map[string]string]) On[S] {
	out := On[S]{ID: on.ID, Results: on.Results}
	v := reflect.ValueOf(&out.Settings).Elem()
	for i := range v.NumField() {
		name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
		v.Field(i).SetString(on.Settings[name])
	}
	return out
}
