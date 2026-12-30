//go:build ee

package eescim

import (
	"cmp"
	"maps"
	"strings"

	"github.com/elimity-com/scim"
	scimerrors "github.com/elimity-com/scim/errors"
	scimfilter "github.com/elimity-com/scim/filter"
	"github.com/elimity-com/scim/schema"
	"github.com/scim2/filter-parser/v2"
)

// maxText is how many bytes the columns of names, email addresses and IDs take.
const maxText = 255

// kept are the attributes of a user that Platrium does something with, by their name in
// lowercase. Each is called what the standard calls it.
var kept = map[string]schema.CoreAttribute{}

func init() {
	for _, a := range schema.CoreUserSchema().Attributes {
		switch a.Name() {
		case "userName", "displayName", "name", "emails", "active":
			kept[strings.ToLower(a.Name())] = a
		}
	}
	for _, a := range schema.CommonAttributes() {
		if a.Name() == schema.CommonAttributeExternalID {
			kept[strings.ToLower(a.Name())] = a
		}
	}
}

// person is a user as a provider describes them: the attributes in kept.
type person scim.ResourceAttributes

// personFrom keeps what matters of what a provider sent.
func personFrom(sent scim.ResourceAttributes) person {
	p := person{}
	for _, a := range kept {
		if v, ok := sent[a.Name()]; ok && v != nil {
			p[a.Name()] = v
		}
	}
	if one, ok := p["emails"].(map[string]any); ok { // Without a list around it.
		p["emails"] = []any{one}
	}
	return p
}

func (p person) text(name string) string {
	s, _ := p[name].(string)
	return strings.TrimSpace(s)
}

func (p person) emails() []map[string]any {
	var out []map[string]any
	all, _ := p["emails"].([]any)
	for _, e := range all {
		if e, ok := e.(map[string]any); ok {
			out = append(out, e)
		}
	}
	return out
}

// facts are what Platrium itself needs to know about a person.
type facts struct {
	externalID, userName, email, name string
	// active is nil if the provider didn't say.
	active *bool
}

func (p person) facts() (facts, error) {
	f := facts{externalID: p.text("externalId"), userName: p.text("userName")}
	if active, ok := p["active"].(bool); ok {
		f.active = &active
	}

	// The main address, else that for work, else the first.
	best := 0
	for _, e := range p.emails() {
		address, _ := e["value"].(string)
		if address = strings.TrimSpace(address); address == "" {
			continue
		}
		rank := 1
		if primary, _ := e["primary"].(bool); primary {
			rank = 3
		} else if kind, _ := e["type"].(string); strings.EqualFold(kind, "work") {
			rank = 2
		}
		if rank > best {
			f.email, best = address, rank
		}
	}
	if f.email == "" && strings.Contains(f.userName, "@") {
		f.email = f.userName
	}

	name, _ := p["name"].(map[string]any)
	part := func(of string) string { s, _ := name[of].(string); return strings.TrimSpace(s) }
	f.name = cmp.Or(p.text("displayName"), part("formatted"), strings.TrimSpace(part("givenName")+" "+part("familyName")), f.userName)

	for what, value := range map[string]string{
		"externalId (the ID that this person also signs in with)": f.externalID, "userName": f.userName, "email address": f.email, "name": f.name,
	} {
		if value == "" || len(value) > maxText {
			return f, invalid("The %s is missing or longer than %d bytes.", what, maxText)
		}
	}
	return f, nil
}

// stored is what is kept to be read back. The rest has columns of its own.
func (p person) stored() map[string]any {
	out := maps.Clone(map[string]any(p))
	delete(out, "externalId")
	delete(out, "active")
	return out
}

// apply changes what an operation of a PATCH request says. The library has checked the types.
func (p person) apply(op scim.PatchOperation) error {
	if op.Path != nil {
		return p.change(op.Op, *op.Path, op.Value)
	}
	values, ok := op.Value.(map[string]any)
	if !ok {
		return scimerrors.ScimErrorInvalidValue
	}
	// Entra puts whole paths in here too, such as "name.givenName".
	for name, value := range values {
		if name == schema.ExtensionEnterpriseUser().ID {
			continue
		}
		path, err := filter.ParsePath([]byte(name))
		if err != nil {
			return scimerrors.ScimErrorInvalidPath
		}
		if err := p.change(op.Op, path, value); err != nil {
			return err
		}
	}
	return nil
}

func (p person) change(op string, path filter.Path, value any) error {
	attribute, ok := kept[strings.ToLower(path.AttributePath.AttributeName)]
	if uri := path.AttributePath.URI(); !ok || uri != "" && uri != schema.UserSchema {
		return nil
	}
	name, sub := attribute.Name(), cmp.Or(path.SubAttributeName(), path.AttributePath.SubAttributeName())
	if a, ok := attribute.SubAttributes().ContainsAttribute(sub); ok {
		sub = a.Name()
	}
	remove := op == scim.PatchOperationRemove
	switch {
	case name == "emails":
		return p.changeEmails(op, path.ValueExpression, sub, value)
	case name == "name":
		parts := map[string]any{}
		if old, ok := p[name].(map[string]any); ok {
			parts = maps.Clone(old)
		}
		if sub == "" && remove {
			parts = nil
		} else if sub == "" {
			given, _ := value.(map[string]any)
			maps.Copy(parts, given)
		} else if remove {
			delete(parts, sub)
		} else {
			parts[sub] = value
		}
		p[name] = parts
	case remove && name == "displayName":
		delete(p, name)
	case remove:
		return scimerrors.ScimErrorMutability
	default:
		p[name] = value
	}
	return nil
}

func (p person) changeEmails(op string, which filter.Expression, sub string, value any) error {
	remove := op == scim.PatchOperationRemove
	if which == nil && sub == "" { // the whole list
		given, _ := value.([]any)
		if op == scim.PatchOperationAdd {
			old, _ := p["emails"].([]any)
			given = append(append([]any{}, old...), given...)
		}
		p["emails"] = given
		if remove {
			delete(p, "emails")
		}
		return nil
	}

	var out []any
	found := false
	for _, e := range p.emails() {
		if which != nil && scimfilter.NewFilterValidator(which, schema.Schema{Attributes: kept["emails"].SubAttributes()}).PassesFilter(e) != nil {
			out = append(out, e)
			continue
		}
		found = true
		if remove && sub == "" {
			continue
		}
		out = append(out, changedEmail(e, remove, sub, value))
	}
	if !found && !remove {
		// Entra sets the address for work of people who have none yet.
		e := map[string]any{}
		if by, ok := which.(*filter.AttributeExpression); ok && by.Operator == filter.EQ {
			e[by.AttributePath.AttributeName] = by.CompareValue
		}
		out = append(out, changedEmail(e, false, sub, value))
	}
	p["emails"] = out
	return nil
}

func changedEmail(e map[string]any, remove bool, sub string, value any) map[string]any {
	e = maps.Clone(e)
	switch given, _ := value.(map[string]any); {
	case sub == "":
		maps.Copy(e, given)
	case remove:
		delete(e, sub)
	default:
		e[sub] = value
	}
	return e
}
