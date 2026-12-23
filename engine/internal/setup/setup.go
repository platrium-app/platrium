// Package setup is the onboarding of a new installation: somebody opens it in a
// browser, names the organization, and becomes its first administrator.
package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"strings"
	"unicode"

	"platrium/internal/apperr"
	"platrium/internal/cluster"
	"platrium/internal/orchestrator"
)

const maxNameLen = 255

// Service sets up a new installation, once.
type Service struct {
	cluster *cluster.Cluster
	tenants *orchestrator.TenantOrchestrator
	// System is shown to the person who sets up the server.
	System System
}

// System names what the server runs on.
type System struct {
	DeploymentType, Database, KeyValueStore, FileStorage string
}

func NewService(c *cluster.Cluster, t *orchestrator.TenantOrchestrator, s System) *Service {
	return &Service{cluster: c, tenants: t, System: s}
}

// Params is what onboarding asks for.
type Params struct {
	OrganizationName string
	AdminName        string
	AdminEmail       string
	AdminPassword    string
}

// Ready says whether onboarding is done.
func (s *Service) Ready(ctx context.Context) (bool, error) { return s.cluster.Ready(ctx) }

// Complete creates the organization and its first administrator, and ends
// onboarding for good. After that, and for everybody who was slower, it returns
// cluster.ErrReady.
func (s *Service) Complete(ctx context.Context, p Params) error {
	// MakeReady checks this too. Here it saves hashing the password.
	if ready, err := s.cluster.Ready(ctx); err != nil {
		return err
	} else if ready {
		return cluster.ErrReady
	}

	name := strings.TrimSpace(p.OrganizationName)
	if name == "" {
		return fmt.Errorf("%w: the organization needs a name", apperr.ErrInvalid)
	}
	if len(name) > maxNameLen {
		return fmt.Errorf("%w: the name of the organization is too long", apperr.ErrInvalid)
	}
	tenant, err := s.tenants.ProvisionNewTenant(ctx, s.cluster.MakeReady, orchestrator.NewTenant{
		Name: name, Alias: aliasFor(name),
		AdminName: p.AdminName, AdminEmail: p.AdminEmail, AdminPassword: p.AdminPassword,
		IsNative: true,
	})
	if errors.Is(err, apperr.ErrConflict) {
		return fmt.Errorf("%w: another organization on this server has the same or a similar name", apperr.ErrInvalid)
	}
	if err != nil {
		return err
	}
	log.Printf("setup: finished, the organization is %s", tenant.ID)
	return nil
}

// aliasFor makes the short name that the organization has in addresses, such as
// "acme-corp" for "Acme Corp.". A name without any usable letters gets "main".
func aliasFor(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r <= unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
		if b.Len() >= 63 {
			break
		}
	}
	if alias := strings.Trim(b.String(), "-"); len(alias) >= 2 {
		return alias
	}
	return "main"
}

// RequiredCode is the `code` in the body of every answer until onboarding is
// done. The web app opens onboarding when it sees it.
const RequiredCode = "SETUP_REQUIRED"

// Gate refuses every request with 503 until onboarding is done, except those to
// the paths in open.
func (s *Service) Gate(open ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, path := range open {
				if r.URL.Path == path {
					next.ServeHTTP(w, r)
					return
				}
			}
			ready, err := s.cluster.Ready(r.Context())
			if err != nil {
				log.Printf("setup: %v", err)
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			if !ready {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusServiceUnavailable)
				json.NewEncoder(w).Encode(map[string]string{
					"code":    RequiredCode,
					"message": "This server is not set up yet. Open it in a browser to finish.",
				})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// RequireJSON refuses a request with a body that isn't declared as JSON. A page
// of another site can only declare it after asking this server, which says no.
// Without this, such a page could set up a server that its visitor can reach.
func RequireJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
				http.Error(w, "the body must be application/json", http.StatusUnsupportedMediaType)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
