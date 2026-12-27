package graphql

import (
	"fmt"
	"maps"
	"slices"

	"platrium/internal/apperr"
	"platrium/internal/framework/form"
)

// MapFormFields describes fields to clients.
func MapFormFields(fields []form.Field) []*FormField {
	out := make([]*FormField, len(fields))
	for i, f := range fields {
		out[i] = &FormField{
			Name: f.Name, Label: f.Label, Help: f.Help, Info: orNil(f.Info), Kind: f.Kind, Required: f.Required, Example: orNil(f.Example),
			Choices: []*FormChoice{}, IsKey: f.Key,
		}
		for _, c := range f.Choices {
			out[i].Choices = append(out[i].Choices, &FormChoice{Value: c.Value, Label: c.Label})
		}
		if f.OnlyIf != nil {
			out[i].OnlyIf = &FormValue{Name: f.OnlyIf.Field, Value: f.OnlyIf.Value}
		}
	}
	return out
}

// MapFormValues is for values that a client may see.
func MapFormValues(values map[string]string) []*FormValue {
	out := []*FormValue{}
	for _, name := range slices.Sorted(maps.Keys(values)) {
		out = append(out, &FormValue{Name: name, Value: values[name]})
	}
	return out
}

// FormValues reads what a client typed.
func FormValues(in []*FormValueInput) (map[string]string, error) {
	out := make(map[string]string, len(in))
	for _, v := range in {
		if _, twice := out[v.Name]; twice {
			return nil, fmt.Errorf("%w: %q is there twice", apperr.ErrInvalid, v.Name)
		}
		out[v.Name] = v.Value
	}
	return out, nil
}
