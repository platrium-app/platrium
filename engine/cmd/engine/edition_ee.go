//go:build ee

package main

import (
	gqlgraphql "github.com/99designs/gqlgen/graphql"
	"github.com/go-chi/chi/v5"

	"platrium/internal/app"
	"platrium/internal/auth"
	"platrium/internal/ee/auditlog"
	eegraphql "platrium/internal/ee/graphql"
	"platrium/internal/ee/licensing"
	eesaml "platrium/internal/ee/saml"
	eescim "platrium/internal/ee/scim"
	"platrium/internal/ee/tenants"
	"platrium/internal/ee/tenantstorage"
	"platrium/internal/graphql"
	"platrium/internal/identity"
	"platrium/internal/orchestrator"
	"platrium/internal/secrets"
)

type edition struct {
	auditLog *auditlog.Service
	license  *licensing.License
	saml     *eesaml.Store
}

// extend returns what the edition adds to every process.
func (e *edition) extend(a *app.App) app.Extension {
	e.auditLog = auditlog.New(a)
	e.license = licensing.New(a.DB, a.Keys, a.Installation.ID)
	return e.auditLog.Extension()
}

// schema plugs in what the edition adds to the engine and returns its GraphQL API.
func (e *edition) schema(a *app.App, core *graphql.Resolver, setup *orchestrator.TenantOrchestrator) gqlgraphql.ExecutableSchema {
	core.FSOps.TenantLimit = tenants.Limit
	return eegraphql.NewSchema(&eegraphql.Resolver{
		Core: core, TenantAdmin: tenants.NewAdmin(a.DB, core.UserStore, setup, e.license),
		AuditLogAdmin:      auditlog.NewAdmin(e.auditLog, core.UserStore, e.license),
		TenantStorageAdmin: tenantstorage.NewAdmin(a.DB, core.UserStore, core.Backends, e.license),
		ProvisioningAdmin:  eescim.NewAdmin(a.DB, core.UserStore, core.IdpStore, e.license, a.Config.AppURL),
		LicenseAdmin:       licensing.NewAdmin(e.license, core.UserStore),
		SamlAdmin:          eesaml.NewAdmin(e.saml, core.UserStore, e.license),
	})
}

// protocols returns how else people can sign in at external identity providers.
func (e *edition) protocols(a *app.App, idps *auth.IdpStore, m auth.AuthManager) map[auth.IdpType]auth.Protocol {
	e.saml = eesaml.NewStore(a.DB, idps, a.Keys, a.Config.Outbound, a.Config.AppURL)
	return map[auth.IdpType]auth.Protocol{auth.IdpTypeSAML: eesaml.NewSignIns(e.saml, a.Keys.Sealer(secrets.PurposeAuthFlow), a.KV, m, e.license)}
}

// routes adds what the edition answers besides that. The routes have no session, and check who
// is asking by themselves.
func (e *edition) routes(r chi.Router, a *app.App, users *identity.UserStore, provisioner *orchestrator.UserOrchestrator) error {
	scim, err := eescim.NewServer(a.DB, users, provisioner, a.Authz, e.license, a.Config.AppURL)
	if err == nil {
		r.Handle(eescim.Path+"/*", scim)
	}
	return err
}
