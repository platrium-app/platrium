//go:build ee

package auditlog

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/framework/form"
	"platrium/internal/infra/db/ent"
)

// Type is a kind of destination. Each has a file of its own, and is in Types.
type Type struct {
	Name, Label, Description string
	Fields                   []form.Field

	// open returns the destination with these settings, or apperr.ErrInvalid.
	open func(client *http.Client, settings map[string]string) (destination, error)
}

// Types is every kind of destination.
var Types = []Type{otlpType}

// destination takes events.
type destination interface {
	// send returns once the destination has the events. lost is how many it took and threw
	// away. An error is a problem, or wraps errRefused if sending the same again won't help.
	send(ctx context.Context, events []audit.Event) (lost int, err error)
}

// problem is an error that administrators of the organization see. It says nothing about the
// network of the server.
type problem string

func (p problem) Error() string { return string(p) }

const unreachable problem = "It can't be reached from this server."

// errRefused says that a destination works, but didn't want these events.
var errRefused = errors.New("it refused the events")

// shown returns what administrators see of an error.
func shown(err error) string {
	var p problem
	if errors.As(err, &p) {
		return string(p)
	}
	return "Something went wrong in the server, and its log says what."
}

func typeOf(name string) (Type, error) {
	i := slices.IndexFunc(Types, func(t Type) bool { return t.Name == name })
	if i < 0 {
		return Type{}, fmt.Errorf("%w: there is no destination of the type %q", apperr.ErrInvalid, name)
	}
	return Types[i], nil
}

// open returns the destination that an organization has set.
func (s *Service) open(row *ent.AuditDestination) (destination, error) {
	t, err := typeOf(row.Type)
	if err != nil {
		return nil, err
	}
	all, err := s.keys.OpenValues(row.Secrets, boundTo(row.TenantID))
	if err != nil {
		return nil, errors.New("the secrets of the destination can't be read")
	}
	maps.Copy(all, row.Settings)
	return t.open(s.client, all)
}
