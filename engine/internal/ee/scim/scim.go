//go:build ee

// Package eescim is how identity providers manage their users and groups by themselves, over
// SCIM 2.0 (RFC 7643 and 7644). A library speaks the protocol. This package stores what it is
// told, by the same rules as everything else.
//
// A provider only ever sees and changes its own users and groups. It knows people by the ID
// that they also sign in with, never by their email address.
package eescim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/elimity-com/scim"
	scimerrors "github.com/elimity-com/scim/errors"
	"github.com/elimity-com/scim/optional"
	"github.com/elimity-com/scim/schema"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/auth"
	"platrium/internal/auth/session"
	"platrium/internal/authz"
	"platrium/internal/ee/licensing"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/scimconnection"
	"platrium/internal/secrets"
)

// Path is where providers send their requests. They are told its whole address.
const Path = "/api/scim/v2"

const (
	// tokenPrefix marks these tokens. Whatever takes a user's tokens refuses them.
	tokenPrefix = "pls_"
	// maxBody is enough for a group with a hundred thousand members.
	maxBody = 10 << 20
	// maxResults is how many users or groups are in one answer.
	maxResults = 200
	// touchInterval is how old last_used_at may be, since a provider asks a lot at once.
	touchInterval = time.Minute
)

// Server answers the requests of identity providers.
type Server struct {
	db          *db.DB
	users       *identity.UserStore
	provisioner auth.UserProvisioner
	members     authz.Membership
	license     *licensing.License
	protocol    http.Handler
}

// NewServer returns the server for an installation at an address.
func NewServer(d *db.DB, us *identity.UserStore, p auth.UserProvisioner, m authz.Membership, l *licensing.License, appURL string) (*Server, error) {
	s := &Server{db: d, users: us, provisioner: p, members: m.ForProvider(), license: l}
	schema.SetAllowStringValues(true) // Entra writes "True" and "False" in quotes
	protocol, err := scim.NewServer(&scim.ServerArgs{
		ServiceProviderConfig: &scim.ServiceProviderConfig{
			MaxResults: maxResults, SupportFiltering: true, SupportPatch: true,
			AuthenticationSchemes: []scim.AuthenticationScheme{{
				Type: scim.AuthenticationTypeOauthBearerToken, Name: "Bearer token", Description: "A token from the admin console", Primary: true,
			}},
		},
		ResourceTypes: []scim.ResourceType{
			{
				ID: optional.NewString("User"), Name: "User", Endpoint: "/Users", Handler: users{s},
				// Providers send far more than Platrium keeps. The rest is ignored.
				Schema: schema.CoreUserSchema(), SchemaExtensions: []scim.SchemaExtension{{Schema: schema.ExtensionEnterpriseUser()}},
			},
			{ID: optional.NewString("Group"), Name: "Group", Endpoint: "/Groups", Handler: groups{s}, Schema: schema.CoreGroupSchema()},
		},
	}, scim.WithBaseURL(address(appURL)))
	if err != nil {
		return nil, fmt.Errorf("failed to set up SCIM: %w", err)
	}
	s.protocol = http.StripPrefix(Path, protocol)
	return s, nil
}

// address is where an installation is reached by providers.
func address(appURL string) string { return strings.TrimRight(appURL, "/") + Path }

// provider is who is asking.
type provider struct {
	id, tenantID, name string
	defaultRole        string
}

type contextKey struct{}

func from(ctx context.Context) provider { return ctx.Value(contextKey{}).(provider) }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, err := s.authenticate(r)
	if err != nil {
		answer := scimerrors.ScimError{Status: http.StatusUnauthorized, Detail: "The token is missing or wrong."}
		if !errors.Is(err, errToken) {
			log.Printf("scim: %v", err)
			answer = scimerrors.ScimErrorInternal
		} else {
			w.Header().Set("WWW-Authenticate", "Bearer")
		}
		w.Header().Set("Content-Type", "application/scim+json")
		w.WriteHeader(answer.Status)
		_ = json.NewEncoder(w).Encode(answer)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	s.protocol.ServeHTTP(w, r.WithContext(ctx))
}

var errToken = errors.New("wrong token")

func (s *Server) authenticate(r *http.Request) (context.Context, error) {
	token, ok := session.BearerFromHeader(r.Header.Get("Authorization"))
	if !ok {
		return nil, errToken
	}
	c, err := s.db.ScimConnection.Query().Where(scimconnection.TokenHash(secrets.HashToken(token))).WithIdp().Only(r.Context())
	if ent.IsNotFound(err) {
		return nil, errToken
	} else if err != nil {
		return nil, fmt.Errorf("failed to look up a token: %w", err)
	}
	if now := time.Now().UTC(); c.LastUsedAt == nil || now.Sub(*c.LastUsedAt) > touchInterval {
		if err := s.db.ScimConnection.UpdateOne(c).SetLastUsedAt(now).Exec(r.Context()); err != nil {
			return nil, fmt.Errorf("failed to note that a token was used: %w", err)
		}
	}
	idp := c.Edges.Idp
	ctx := audit.As(r.Context(), c.TenantID, audit.Party{Type: "identity_provider", ID: idp.ID, Name: idp.Name},
		audit.Party{Type: "provisioning_token", ID: c.ID, Name: c.TokenPrefix})
	return context.WithValue(ctx, contextKey{}, provider{id: idp.ID, tenantID: c.TenantID, name: idp.Name, defaultRole: idp.DefaultRole}), nil
}

// failure turns an error into one that the provider's administrators can read. What isn't
// theirs to know only goes to the log.
func failure(err error) error {
	var known scimerrors.ScimError
	status, kind := 0, scimerrors.ScimType("")
	switch {
	case err == nil:
		return nil
	case errors.As(err, &known):
		return known
	case errors.Is(err, apperr.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, apperr.ErrConflict):
		status, kind = http.StatusConflict, scimerrors.ScimTypeUniqueness
	case errors.Is(err, apperr.ErrInvalid):
		status, kind = http.StatusBadRequest, scimerrors.ScimTypeInvalidValue
	case errors.Is(err, authz.ErrForbidden):
		status = http.StatusForbidden
	default:
		log.Printf("scim: %v", err)
		return scimerrors.ScimErrorInternal
	}
	return scimerrors.ScimError{Status: status, ScimType: kind, Detail: err.Error()}
}

func invalid(format string, a ...any) error {
	return scimerrors.ScimError{Status: http.StatusBadRequest, ScimType: scimerrors.ScimTypeInvalidValue, Detail: fmt.Sprintf(format, a...)}
}

func taken(format string, a ...any) error {
	return scimerrors.ScimError{Status: http.StatusConflict, ScimType: scimerrors.ScimTypeUniqueness, Detail: fmt.Sprintf(format, a...)}
}
