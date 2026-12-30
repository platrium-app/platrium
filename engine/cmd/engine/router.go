package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"

	"platrium/internal/api"
	"platrium/internal/app"
	"platrium/internal/auth"
	"platrium/internal/auth/actor"
	"platrium/internal/auth/protocol/local"
	"platrium/internal/auth/protocol/oidc"
	"platrium/internal/auth/session"
	"platrium/internal/auth/token"
	"platrium/internal/clientaddr"
	"platrium/internal/config"
	"platrium/internal/fstransfer"
	"platrium/internal/graphql"
	"platrium/internal/identity"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/telemetry"
	"platrium/internal/notifications"
	"platrium/internal/orchestrator"
	"platrium/internal/ratelimit"
	"platrium/internal/restapi"
	"platrium/internal/search"
	"platrium/internal/secrets"
	"platrium/internal/setup"
	"platrium/internal/workspace"
	"platrium/ui"

	gqlgraphql "github.com/99designs/gqlgen/graphql"
	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/extension"
	"github.com/99designs/gqlgen/graphql/handler/lru"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	"github.com/99designs/gqlgen/graphql/playground"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/vektah/gqlparser/v2/ast"
)

// newRouter puts together everything that the engine answers. It also returns the GraphQL API
// that is part of it.
func newRouter(a *app.App, edition *edition) (*chi.Mux, gqlgraphql.ExecutableSchema, error) {
	// Setup Identity Domain
	tenantStore := identity.NewTenantStore(a.DB)
	groupStore := identity.NewGroupStore(a.DB)
	policyStore := identity.NewPolicyStore(a.DB)
	userStore := identity.NewUserStore(a.DB)
	deviceStore := identity.NewEntDeviceStore(a.DB)

	// Setup Auth Domain
	idpStore := auth.NewIdpStore(a.DB)
	tokenStore := token.NewStore(a.DB, deviceStore, token.DefaultIdleTimeout)
	codeStore := token.NewCodeStore(a.KV)

	// Setup Cross-Domain Orchestrators
	userOrchestrator := orchestrator.NewUserOrchestrator(userStore, a.FSOps)
	localUserStore := local.NewLocalUserStore(a.DB, userOrchestrator)
	tenantOrchestrator := orchestrator.NewTenantOrchestrator(tenantStore, idpStore, localUserStore)

	// Onboarding, which creates the first administrator
	firstStorage := storage.AttachedFSType
	if a.Config.Deployment == config.Cluster {
		firstStorage = ""
	}
	setupService := setup.NewService(a.Installation, tenantOrchestrator, setup.System{
		DeploymentType: string(a.Config.Deployment), Database: a.Config.DB.DriverName(),
		KeyValueStore: a.Config.KV.Driver(), FileStorage: firstStorage,
	})
	if a.Config.Setup.TestAccount {
		if err := setupService.CompleteWithTestAccount(context.Background()); err != nil {
			return nil, nil, fmt.Errorf("failed to create the test account: %w", err)
		}
	}
	if ready, err := setupService.Ready(context.Background()); err != nil {
		return nil, nil, fmt.Errorf("failed to read the setup state: %w", err)
	} else if !ready {
		log.Printf("setup: open %s to create the first administrator", a.Config.AppURL)
	}

	// Web sign-ins and the limits for them
	sessionManager := session.NewManager()
	if a.Redis != nil {
		sessionManager.Store = session.NewRedisStore(a.Redis, a.Installation.ID)
	}
	clients := clientaddr.New(a.Config.Clients)
	limits := ratelimit.New(clients, a.Redis, a.Installation.ID)

	// Setup HTTP Routers
	attachedFsHandler := api.NewAttachedFSHandler(a.Storage)

	actors := actor.NewResolver(a.Authz, userStore)
	restAPI := restapi.NewRestAPI(a.Config.Auth, a.Keys, a.FSOps, actors, a.Chunks, a.Storage, idpStore, userStore, localUserStore, sessionManager, tokenStore, codeStore)
	restAPI.Transfers = fstransfer.New(a.DB, a.Manifests, a.Authz, a.FSOps)
	restAPI.FileTokens = token.NewFileStore(a.DB)
	restAPI.Setup = setupService
	restAPI.Devices = notifications.NewDevices(a.DB, a.Broker.Push)
	if a.Pushes {
		restAPI.Push = a.Broker.Push
	}

	// OpenID Connect sign-in
	oidcEndpoints, err := oidc.NewEndpoints(a.Config.AppURL)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read OIDC endpoint settings: %w", err)
	}
	authManager := auth.NewManager(a.DB, idpStore, userStore, userOrchestrator, sessionManager)
	oidcStore := oidc.NewStore(a.DB, idpStore, a.Keys)
	oidcClient := oidc.NewClient(oidcEndpoints, a.Keys.Sealer(secrets.PurposeAuthFlow), a.Config.Outbound)
	restAPI.Protocols = edition.protocols(a, idpStore, authManager)
	restAPI.Protocols[auth.IdpTypeOIDC] = oidc.NewHandler(idpStore, oidcStore, oidcClient, authManager)

	strictHandler := restapi.NewStrictHandler(restAPI, []restapi.StrictMiddlewareFunc{restapi.WithExchange})

	router := chi.NewRouter()
	router.Use(api.TokenFromAddress) // before the log
	router.Use(telemetry.HTTP)
	router.Use(a.Audit.Middleware(clients.Of, clients.Program))
	router.Use(middleware.Logger)
	router.Use(middleware.Recoverer)

	// CORS Settings for Browser Fetch APIs
	router.Use(cors.Handler(cors.Options{
		AllowedOrigins:   []string{"http://*:3000", "http://*:5173"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-CSRF-Token", "User-Agent"},
		ExposedHeaders:   []string{"Link"},
		AllowCredentials: true,
	}))

	// Setup GraphQL
	gqlResolver := &graphql.Resolver{
		FSOps:        a.FSOps,
		Authz:        a.Authz,
		Actors:       actors,
		DriveOrch:    orchestrator.NewDriveOrchestrator(a.DB, a.FSOps, a.Authz, userStore, policyStore),
		Broker:       a.Broker,
		SignedIn:     session.SignedIn(sessionManager, tokenStore),
		TenantStore:  tenantStore,
		UserStore:    userStore,
		GroupStore:   groupStore,
		IdpStore:     idpStore,
		UserAdmin:    orchestrator.NewUserAdmin(a.DB, userStore, idpStore, localUserStore),
		GroupAdmin:   orchestrator.NewGroupAdmin(a.DB, groupStore, userStore, idpStore, a.Authz),
		StorageAdmin: orchestrator.NewStorageAdmin(a.DB, a.FSOps, userStore),
		Jobs:         a.Jobs,
		Queues:       a.Queues,
		Backends:     a.Backends,
		Workspace:    workspace.New(a.Config.Workspace, a.Config.Outbound, a.DB, a.FSOps, restAPI.FileTokens),
		Searcher:     search.New(a.DB, a.FSOps, a.Authz),
		IdpAdmin:     orchestrator.NewIdpAdmin(userStore, idpStore, oidcStore, oidcClient, oidcEndpoints),
	}
	schema := edition.schema(a, gqlResolver, tenantOrchestrator)
	graphqlSrv := newGraphQLServer(tokenStore, schema)

	graphqlSrv.SetErrorPresenter(graphql.ErrorPresenter)
	graphql.Measure(graphqlSrv)

	// GraphQL Routes
	router.Route("/graphql", func(r chi.Router) {
		r.Use(setupService.Gate())
		r.Use(sessionManager.LoadAndSave)
		r.Use(session.Middleware(sessionManager))
		r.Use(session.Bearer(tokenStore))
		r.Use(actors.Middleware)
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Upgrade") == "websocket" {
					r.Header.Del("Origin")
				}
				next.ServeHTTP(w, r)
			})
		})

		r.Handle("/", graphqlSrv)
		r.Handle("/playground", playground.Handler("GraphQL playground", "/graphql"))
	})
	router.Handle("/playground", playground.Handler("GraphQL playground", "/graphql"))

	// It has tokens of its own, which nothing under /api knows.
	router.Post(api.StorageEventsRoute, api.StorageEvents(a.Backends))
	if err := edition.routes(router, a, userStore, userOrchestrator); err != nil {
		return nil, nil, err
	}
	router.Route("/api", func(r chi.Router) {
		r.Use(setupService.Gate("/api/setup", "/api/health", "/api/health/ready"))
		r.Use(onlyPath("/api/setup", setup.RequireJSON))
		r.Use(restAPI.AcceptFileTokens("/api"))
		r.Use(sessionManager.LoadAndSave)
		r.Use(session.Middleware(sessionManager))
		r.Use(session.Bearer(tokenStore))
		r.Use(actors.Middleware)
		r.Use(onlyPath("/api/auth/token", limits.ByIP("token", 20, time.Minute)))
		r.Use(onlyPath("/api/setup", limits.ByIP("setup", 60, time.Minute)))
		// Each sign-in start stores a record for a few minutes, and a password
		// login is guessable: bound both per address.
		r.Use(onlyPath("/api/auth/login", limits.ByIP("login", 60, time.Minute)))

		r.Get("/health", HealthHandler)
		r.Get("/health/ready", readyHandler(a))
		r.Mount("/attachedfs", attachedFsHandler.Routes())
		for _, protocol := range restAPI.Protocols {
			protocol.Routes(r)
		}

		// OpenAPI Generated Routes (Strict Server Mode)
		restapi.HandlerFromMux(strictHandler, r)
	})

	// UI Route (Must be the last route registered so it catches all non-API paths)
	router.Handle("/*", ui.Handler(a.Config.DevUIProxy))
	return router, schema, nil
}

// onlyPath applies a middleware to a single path and leaves the rest of the
// router alone.
func onlyPath(path string, middleware func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		applied := middleware(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == path {
				applied.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// newGraphQLServer is gqlgen's default server plus bearer auth for websocket
// subscriptions. Browsers authenticate the upgrade request with their cookie;
// native clients send {"Authorization": "Bearer ..."} in connection_init.
func newGraphQLServer(tokens *token.Store, es gqlgraphql.ExecutableSchema) *handler.Server {
	srv := handler.New(es)
	srv.AddTransport(transport.Websocket{
		KeepAlivePingInterval: 10 * time.Second,
		InitFunc: func(ctx context.Context, payload transport.InitPayload) (context.Context, *transport.InitPayload, error) {
			secret, ok := session.BearerFromHeader(payload.Authorization())
			if !ok {
				return ctx, &payload, nil
			}
			ctx, err := session.WithBearer(ctx, tokens, secret)
			return ctx, &payload, err
		},
	})
	srv.AddTransport(transport.Options{})
	srv.AddTransport(transport.GET{})
	srv.AddTransport(transport.POST{})
	srv.AddTransport(transport.MultipartForm{})
	srv.SetQueryCache(lru.New[*ast.QueryDocument](1000))
	srv.Use(extension.Introspection{})
	srv.Use(extension.AutomaticPersistedQuery{Cache: lru.New[string](100)})
	return srv
}
