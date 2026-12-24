package worker

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"platrium/internal/apperr"
)

// ArgType is what kind of value an arg takes.
type ArgType string

const (
	ArgString  ArgType = "STRING"
	ArgNumber  ArgType = "NUMBER"
	ArgBoolean ArgType = "BOOLEAN"
	// ArgJSON is any JSON. Only the job knows what fits.
	ArgJSON ArgType = "JSON"
)

// Arg describes one of a job's args, so that somebody can fill it in.
type Arg struct {
	Name     string
	Type     ArgType
	Required bool
	Help     string

	field int // its place in the struct
	whole bool
}

// describeArgs reads what args a job takes from their struct. Every field is one:
//
//	Days int `json:"days,omitempty" help:"How many days back to look."`
//
// Its name and help come from the tags, and it is required unless it has
// omitempty.
func describeArgs(t reflect.Type) ([]Arg, error) {
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("its args are a %s and not a struct", t.Kind())
	}
	args := make([]Arg, t.NumField())
	for i := range args {
		f := t.Field(i)
		name, options, _ := strings.Cut(f.Tag.Get("json"), ",")
		a := Arg{
			Name: name, Help: f.Tag.Get("help"), field: i,
			Required: !strings.Contains(options, "omitempty"),
		}
		switch kind := f.Type.Kind(); {
		case f.Type == reflect.TypeFor[json.RawMessage]():
			a.Type = ArgJSON
		case kind == reflect.String:
			a.Type = ArgString
		case kind == reflect.Bool:
			a.Type = ArgBoolean
		case kind == reflect.Int || kind == reflect.Int64:
			a.Type, a.whole = ArgNumber, true
		case kind == reflect.Float64:
			a.Type = ArgNumber
		default:
			return nil, fmt.Errorf("its arg %s is a %s, but only string, bool, int, int64, float64 and json.RawMessage work", f.Name, f.Type)
		}
		switch {
		case !f.IsExported() || f.Anonymous:
			return nil, fmt.Errorf("its arg %s must be an exported field", f.Name)
		case name == "" || name == "-":
			return nil, fmt.Errorf("its arg %s has no name in a json tag", f.Name)
		case a.Help == "":
			return nil, fmt.Errorf("its arg %s has no help tag", f.Name)
		}
		args[i] = a
	}
	return args, nil
}

// parseArgs turns JSON into the args of a job. It refuses args that the job
// doesn't take, that are missing, or that have the wrong type.
func parseArgs[A Args](raw []byte) (Args, error) {
	var out A
	v := reflect.ValueOf(&out).Elem()
	known, err := describeArgs(v.Type())
	if err != nil {
		return nil, err
	}
	var given map[string]json.RawMessage
	if err := json.Unmarshal(raw, &given); err != nil {
		return nil, fmt.Errorf("%w: the args must be a JSON object", apperr.ErrInvalid)
	}
	for _, a := range known {
		value, ok := given[a.Name]
		delete(given, a.Name)
		if !ok || bytes.Equal(value, []byte("null")) {
			if a.Required {
				return nil, fmt.Errorf("%w: the arg %s is missing", apperr.ErrInvalid, a.Name)
			}
			continue
		}
		if err := json.Unmarshal(value, v.Field(a.field).Addr().Interface()); err != nil {
			return nil, fmt.Errorf("%w: the arg %s must be %s", apperr.ErrInvalid, a.Name, a.expects())
		}
	}
	for name := range given {
		return nil, fmt.Errorf("%w: there is no arg %q", apperr.ErrInvalid, name)
	}
	if c, ok := any(out).(CheckedArgs); ok {
		if err := c.Check(); err != nil {
			return nil, fmt.Errorf("%w: %w", apperr.ErrInvalid, err)
		}
	}
	return out, nil
}

func (a Arg) expects() string {
	switch {
	case a.Type == ArgString:
		return "text"
	case a.Type == ArgBoolean:
		return "true or false"
	case a.Type == ArgJSON:
		return "JSON"
	case a.whole:
		return "a whole number"
	default:
		return "a number"
	}
}
