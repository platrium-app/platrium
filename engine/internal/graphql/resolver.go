package graphql

import (
	"context"

	"platrium/internal/auth"
	"platrium/internal/auth/actor"
	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/identity"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
	"platrium/internal/notifications"
	"platrium/internal/orchestrator"
	"platrium/internal/search"
	"platrium/internal/worker"
	"platrium/internal/workspace"
)

// This file will not be regenerated automatically.
//
// It serves as dependency injection for your app, add any dependencies you require
// here.

type Resolver struct {
	FSOps     *fsops.FSOps
	Authz     authz.Authorizer
	Actors    *actor.Resolver
	DriveOrch *orchestrator.DriveOrchestrator
	Broker    *notifications.Broker
	// SignedIn returns an error if the session or token of an open connection has ended
	// since. Requests don't need it, only what outlives them.
	SignedIn     func(ctx context.Context) error
	UserStore    *identity.UserStore
	GroupStore   *identity.GroupStore
	TenantStore  *identity.TenantStore
	IdpStore     *auth.IdpStore
	UserAdmin    *orchestrator.UserAdmin
	GroupAdmin   *orchestrator.GroupAdmin
	IdpAdmin     *orchestrator.IdpAdmin
	StorageAdmin *orchestrator.StorageAdmin
	Jobs         *worker.JobController
	Queues       *queue.Controller
	Backends     *storage.Backends
	Workspace    *workspace.Workspace
	Searcher     *search.Search
}
