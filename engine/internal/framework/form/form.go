// Package form describes values that an administrator fills in, so that a client can
// ask for them without knowing what they are for.
package form

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"platrium/internal/apperr"
)

// Kind is how to ask for a value.
type Kind string

const (
	Text Kind = "TEXT"
	// Secret is a value that nobody gets to see again.
	Secret Kind = "SECRET"
	OneOf  Kind = "CHOICE"
)

// Field describes a value.
type Field struct {
	Name, Label, Help string
	Kind              Kind
	Required          bool
	Example           string
	// Info explains more than Help does, for those who ask. It is empty if there is no need.
	Info    string
	Choices []Choice
	// OnlyIf says which value another field must have for this one to be asked for. It
	// is nil if it always is.
	OnlyIf *Condition
	// Key says that the field is part of the keys, which can be replaced later.
	Key bool
	// Place says that the field is about where something is, so what was made there would
	// be left behind if it changed.
	Place bool
}

// Choice is one of the values that a field can have.
type Choice struct{ Value, Label string }

// Condition is met if the field with this name has this value.
type Condition struct{ Field, Value string }

// maxValue is how many bytes a value may have.
const maxValue = 4096

// Of returns the fields of S: a struct of strings, whose tags say how to ask for them.
//
//	Key string `json:"key" label:"Access key" help:"Where to find it." kind:"secret"`
//
// kind is text if there is none, or secret or choice. A choice has choices:"a=The
// first,b=Another", of which the first is chosen at the start. example shows what a
// value looks like, and info explains more to those who ask. A field is required unless its json tag has omitempty. With
// if:"other=a" it is only asked for while the field "other" has the value "a". role:"key"
// or role:"place" sets Key or Place.
//
// It panics if that makes no sense, so call it while the engine starts.
func Of[S any]() []Field {
	fields, err := describe(reflect.TypeFor[S]())
	if err != nil {
		panic(fmt.Sprintf("the form %s: %v", reflect.TypeFor[S](), err))
	}
	return fields
}

func describe(t reflect.Type) ([]Field, error) {
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("it is a %s and not a struct", t.Kind())
	}
	fields := make([]Field, t.NumField())
	for i := range fields {
		s := t.Field(i)
		name, options, _ := strings.Cut(s.Tag.Get("json"), ",")
		f := Field{
			Name: name, Label: s.Tag.Get("label"), Help: s.Tag.Get("help"), Example: s.Tag.Get("example"),
			Info: s.Tag.Get("info"),
			Kind: Kind(strings.ToUpper(s.Tag.Get("kind"))), Required: !strings.Contains(options, "omitempty"),
			Key: s.Tag.Get("role") == "key", Place: s.Tag.Get("role") == "place",
		}
		if f.Kind == "" {
			f.Kind = Text
		}
		if all := s.Tag.Get("choices"); all != "" {
			for c := range strings.SplitSeq(all, ",") {
				value, label, _ := strings.Cut(c, "=")
				f.Choices = append(f.Choices, Choice{value, label})
			}
		}
		if other, value, ok := strings.Cut(s.Tag.Get("if"), "="); ok {
			f.OnlyIf = &Condition{other, value}
		}
		switch {
		case s.Type.Kind() != reflect.String || !s.IsExported():
			return nil, fmt.Errorf("the setting %s must be an exported string", s.Name)
		case name == "" || name == "-" || f.Label == "" || f.Help == "":
			return nil, fmt.Errorf("the setting %s needs the tags json, label and help", s.Name)
		case !slices.Contains([]Kind{Text, Secret, OneOf}, f.Kind):
			return nil, fmt.Errorf("the setting %s has an unknown kind", s.Name)
		case (f.Kind == OneOf) != (len(f.Choices) > 0):
			return nil, fmt.Errorf("the setting %s must have choices if it is a choice, and only then", s.Name)
		case f.OnlyIf != nil && !slices.ContainsFunc(fields[:i], func(o Field) bool { return o.Name == f.OnlyIf.Field }):
			return nil, fmt.Errorf("the setting %s depends on one that doesn't come before it", s.Name)
		}
		fields[i] = f
	}
	return fields, nil
}

// asked says whether a field is asked for, given the other values.
func (f Field) asked(values map[string]string) bool {
	return f.OnlyIf == nil || values[f.OnlyIf.Field] == f.OnlyIf.Value
}

// Check returns apperr.ErrInvalid if somebody filled the fields in wrongly.
func Check(fields []Field, values map[string]string) error {
	known := map[string]bool{}
	for _, f := range fields {
		known[f.Name] = true
		value := values[f.Name]
		switch {
		case value != "" && !f.asked(values):
			return fmt.Errorf("%w: %s isn't needed", apperr.ErrInvalid, f.Label)
		case value == "" && f.Required && f.asked(values):
			return fmt.Errorf("%w: %s is missing", apperr.ErrInvalid, f.Label)
		case value == "":
		case len(value) > maxValue || !utf8.ValidString(value) || strings.ContainsRune(value, 0):
			return fmt.Errorf("%w: %s must be text of at most %d bytes", apperr.ErrInvalid, f.Label, maxValue)
		case f.Kind == OneOf && !slices.ContainsFunc(f.Choices, func(c Choice) bool { return c.Value == value }):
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

// Split separates the secrets from the other values. Empty ones are left out.
func Split(fields []Field, values map[string]string) (shown, secret map[string]string) {
	shown, secret = map[string]string{}, map[string]string{}
	for _, f := range fields {
		switch value := values[f.Name]; {
		case value == "":
		case f.Kind == Secret:
			secret[f.Name] = value
		default:
			shown[f.Name] = value
		}
	}
	return shown, secret
}

// Keep returns the values with the secrets that were left empty, which nobody could see
// to type them again. One that isn't asked for any more goes. Those of the keys go if the rest of the keys is empty too.
func Keep(fields []Field, values, kept map[string]string) map[string]string {
	noKeys := false
	for _, f := range Keys(fields) {
		if f.Kind != Secret {
			if values[f.Name] != "" {
				noKeys = false
				break
			}
			noKeys = true
		}
	}
	out := maps.Clone(values)
	if out == nil {
		out = map[string]string{}
	}
	for _, f := range fields {
		if f.Kind == Secret && out[f.Name] == "" && kept[f.Name] != "" && f.asked(out) && !(f.Key && noKeys) {
			out[f.Name] = kept[f.Name]
		}
	}
	return out
}

// Keys returns the fields that are part of the keys.
func Keys(fields []Field) []Field {
	return slices.DeleteFunc(slices.Clone(fields), func(f Field) bool { return !f.Key })
}

// ReplaceKeys returns the values with other keys. Both or none of them may be left empty
// if they aren't required, so an old one never stays.
func ReplaceKeys(fields []Field, values, keys map[string]string) (map[string]string, error) {
	if err := Check(Keys(fields), keys); err != nil {
		return nil, err
	}
	out := maps.Clone(values)
	if out == nil {
		out = map[string]string{}
	}
	for _, f := range Keys(fields) {
		delete(out, f.Name)
	}
	maps.Copy(out, keys)
	return out, Check(fields, out)
}

// Into puts values into the struct that Of described.
func Into[S any](values map[string]string) S {
	var out S
	v := reflect.ValueOf(&out).Elem()
	for i := range v.NumField() {
		name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
		v.Field(i).SetString(values[name])
	}
	return out
}
