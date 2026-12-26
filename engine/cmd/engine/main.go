package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"platrium/internal/api"
	"platrium/internal/auth"
	"platrium/internal/auth/actor"
	"platrium/internal/auth/protocol/local"
	"platrium/internal/auth/protocol/oidc"
	"platrium/internal/auth/session"
	"platrium/internal/auth/token"
	"platrium/internal/authz/sqlauthz"
	"platrium/internal/cluster"
	"platrium/internal/config"
	"platrium/internal/connectors/redis"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer"
	"platrium/internal/graphql"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/devicepush"
	"platrium/internal/infra/kvstore"
	"platrium/internal/infra/livebus"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
	"platrium/internal/notifications"
	"platrium/internal/orchestrator"
	"platrium/internal/ratelimit"
	"platrium/internal/restapi"
	"platrium/internal/search"
	"platrium/internal/secrets"
	"platrium/internal/setup"
	"platrium/internal/worker"
	"platrium/internal/worker/jobs"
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
	"github.com/redis/go-redis/v9"
	"github.com/vektah/gqlparser/v2/ast"
)

// @title           Platrium Core API
// @version         1.0.0
// @description     Core API for Platrium artifact management.
// @host            localhost:3000
// @BasePath        /
func main() {
	if slices.Contains(os.Args[1:], "--help") {
		fmt.Print(config.Usage())
		return
	}
	cfg, err := config.Load()
	if err != nil {
		var problems config.Problems
		if !errors.As(err, &problems) {
			log.Fatalf("failed to read the settings: %v", err)
		}
		fmt.Fprintf(os.Stderr, "platrium can't start:\n  %s\n\nRun it with --help to see every setting.\n", strings.Join(problems, "\n  "))
		os.Exit(1)
	}
	keys := secrets.New(cfg.Secrets.Key)

	kvStore, err := kvstore.Open(context.Background(), cfg.KV)
	if err != nil {
		log.Fatalf("failed to initialize KV store: %v", err)
	}
	defer kvStore.Close()
	log.Println("kv store initialized successfully")

	database, err := db.Open(context.Background(), cfg.DB)
	if err != nil {
		log.Fatalf("failed to initialize database: %v", err)
	}
	defer database.Close()
	log.Println("database initialized successfully")

	// Apart from missing tables, nothing is written before this engine is known
	// to be in the right place.
	installation, err := cluster.Join(context.Background(), database, kvStore, cluster.Settings{
		DeploymentType: string(cfg.Deployment),
		KeyFingerprint: keys.Fingerprint(),
	})
	if err != nil {
		log.Fatalf("this engine can't join the installation: %v", err)
	}

	queues, err := queue.NewController(context.Background(), database, keys, installation.ID, cfg.Queue.Backends(cfg.Deployment == config.Cluster))
	if err != nil {
		log.Fatalf("failed to open the queues: %v", err)
	}

	// Notifications
	bus, err := livebus.Open(context.Background(), cfg.Live, installation.ID)
	if err != nil {
		log.Fatalf("failed to open the live bus: %v", err)
	}
	pusher, err := devicepush.Open(context.Background(), cfg.Push)
	if err != nil {
		log.Fatalf("failed to set up push notifications: %v", err)
	}

	// Initialize Chunk Store
	chunkStore := fsops.NewChunkStore(kvStore)

	// Setup Storage
	storageManager := storage.NewManager(chunkStore, queues)
	attachedFS := storage.AttachedFS{
		Store: storage.NewAttachedFSStore(kvStore), Queues: queues, AppURL: cfg.AppURL, Keys: keys, Disks: installation,
	}
	storageBackends := storage.NewBackends(database, storageManager, keys,
		attachedFS.Type(), storage.S3{Queues: queues, AppURL: cfg.AppURL}.Type())
	manifests := fsops.NewManifestStore(kvStore)
	authorizer := sqlauthz.New(database)
	fsOps := fsops.NewFSOps(database, manifests, authorizer)
	fsOps.ChunkStore = chunkStore
	fsOps.TrashRetention = cfg.Trash.Retention()
	fsOps.FeedEpoch = installation.FeedEpoch

	// Background jobs
	jobController, err := worker.NewJobController(database, queues, jobs.All(jobs.Deps{
		DB: database, FSOps: fsOps, Manifests: manifests, Chunks: chunkStore, Storage: storageManager, Backends: storageBackends,
		Devices: notifications.NewDevices(database, nil), Push: pusher,
	}))
	if err != nil {
		log.Fatalf("failed to set up the background jobs: %v", err)
	}

	var requestPush func(context.Context, notifications.Message) error
	if pusher != nil {
		requestPush = func(ctx context.Context, m notifications.Message) error { return jobController.Request(ctx, m) }
	}
	broker := notifications.NewBroker(bus, requestPush)
	if err := broker.Start(context.Background()); err != nil {
		log.Fatalf("failed to listen to the live bus: %v", err)
	}
	database.DriveChanged = func(driveID string, generation int64) {
		broker.Publish(&notifications.DriveChanged{DriveID: driveID, Generation: generation})
	}

	fsOps.VersionAdded = func(ctx context.Context, fileID string) {
		// If this is lost, the next save of the file asks again.
		if err := jobController.Request(ctx, jobs.ThinVersionsArgs{FileID: fileID}); err != nil {
			log.Printf("failed to request the thinning of versions: %v", err)
		}
	}

	fsOps.DeletedForever = func(ctx context.Context) {
		// If this is lost, it is purged within the hour.
		if err := jobController.Request(ctx, jobs.PurgeExpiredTrashArgs{}); err != nil {
			log.Printf("failed to request the purge of the trash: %v", err)
		}
	}

	storageBackends.Changed = func() { broker.Publish(notifications.StorageChanged{}) }
	storageBackends.Request = func(ctx context.Context, args storage.ProvisionArgs) error { return jobController.Request(ctx, args) }
	if err := storageBackends.EnsureFirst(context.Background(), cfg.Storage); err != nil {
		log.Fatalf("failed to set up the storage: %v", err)
	}
	if err := storageBackends.Start(context.Background(), broker.Follow([]string{notifications.StorageTopic}).Changed()); err != nil {
		log.Fatalf("failed to open the storage: %v", err)
	}

	// Setup Identity Domain
	tenantStore := identity.NewTenantStore(database)
	groupStore := identity.NewGroupStore(database)
	policyStore := identity.NewPolicyStore(database)
	userStore := identity.NewUserStore(database)
	deviceStore := identity.NewEntDeviceStore(database)

	// Setup Auth Domain
	idpStore := auth.NewIdpStore(database)
	tokenStore := token.NewStore(database, deviceStore, token.DefaultIdleTimeout)
	codeStore := token.NewCodeStore(kvStore)

	// Setup Cross-Domain Orchestrators
	userOrchestrator := orchestrator.NewUserOrchestrator(userStore, fsOps)
	localUserStore := local.NewLocalUserStore(database, userOrchestrator)
	tenantOrchestrator := orchestrator.NewTenantOrchestrator(tenantStore, idpStore, localUserStore)

	// Onboarding, which creates the first administrator
	setupService := setup.NewService(installation, tenantOrchestrator, setup.System{
		DeploymentType: string(cfg.Deployment), Database: cfg.DB.DriverName(),
		KeyValueStore: cfg.KV.Driver(), FileStorage: storage.AttachedFSType,
	})
	if cfg.Setup.TestAccount {
		if err := setupService.CompleteWithTestAccount(context.Background()); err != nil {
			log.Fatalf("failed to create the test account: %v", err)
		}
	}
	if ready, err := setupService.Ready(context.Background()); err != nil {
		log.Fatalf("failed to read the setup state: %v", err)
	} else if !ready {
		log.Printf("setup: open %s to create the first administrator", cfg.AppURL)
	}

	// Web sign-ins and the limits for them
	sessionManager := session.NewManager()
	var redisClient redis.UniversalClient
	if cfg.Redis.URL != "" {
		if redisClient, err = redisconn.Open(context.Background(), cfg.Redis.URL); err != nil {
			log.Fatal(err)
		}
		sessionManager.Store = session.NewRedisStore(redisClient, installation.ID)
	}
	limits := ratelimit.New(redisClient, installation.ID)

	// Setup HTTP Routers
	attachedFsHandler := api.NewAttachedFSHandler(storageManager) // we should give it storageManager isntead.

	actors := actor.NewResolver(authorizer, userStore)
	restAPI := restapi.NewRestAPI(cfg.Auth, keys, fsOps, actors, chunkStore, storageManager, idpStore, userStore, localUserStore, sessionManager, tokenStore, codeStore)
	restAPI.Transfers = fstransfer.New(database, manifests, authorizer, fsOps)
	restAPI.FileTokens = token.NewFileStore(database)
	restAPI.Setup = setupService
	restAPI.Devices = notifications.NewDevices(database, broker.Push)
	if pusher != nil {
		restAPI.Push = broker.Push
	}

	// OpenID Connect sign-in
	oidcEndpoints, err := oidc.NewEndpoints(cfg.AppURL)
	if err != nil {
		log.Fatalf("failed to read OIDC endpoint settings: %v", err)
	}
	authManager := auth.NewManager(database, idpStore, userStore, userOrchestrator, sessionManager)
	oidcStore := oidc.NewStore(database, idpStore, keys)
	oidcClient := oidc.NewClient(oidcEndpoints, keys.Sealer(secrets.PurposeAuthFlow))
	oidcHandler := oidc.NewHandler(idpStore, oidcStore, oidcClient, authManager)
	restAPI.OIDC = oidcHandler

	strictHandler := restapi.NewStrictHandler(restAPI, []restapi.StrictMiddlewareFunc{restapi.WithExchange})

	router := chi.NewRouter()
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
		FSOps:        fsOps,
		Authz:        authorizer,
		Actors:       actors,
		DriveOrch:    orchestrator.NewDriveOrchestrator(database, fsOps, authorizer, userStore, policyStore),
		Broker:       broker,
		SignedIn:     session.SignedIn(sessionManager, tokenStore),
		TenantStore:  tenantStore,
		UserStore:    userStore,
		GroupStore:   groupStore,
		IdpStore:     idpStore,
		UserAdmin:    orchestrator.NewUserAdmin(database, userStore, idpStore, localUserStore),
		StorageAdmin: orchestrator.NewStorageAdmin(database, fsOps, userStore),
		Jobs:         jobController,
		Queues:       queues,
		Backends:     storageBackends,
		Workspace:    workspace.New(cfg.Workspace, database, fsOps, restAPI.FileTokens),
		Searcher:     search.New(database, fsOps, authorizer),
		IdpAdmin:     orchestrator.NewIdpAdmin(userStore, idpStore, oidcStore, oidcClient, oidcEndpoints),
	}
	graphqlSrv := newGraphQLServer(tokenStore, addEdition(gqlResolver, database, tenantOrchestrator))

	graphqlSrv.SetErrorPresenter(graphql.ErrorPresenter)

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

	router.Route("/api", func(r chi.Router) {
		r.Use(setupService.Gate("/api/setup", "/api/health"))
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
		r.Mount("/attachedfs", attachedFsHandler.Routes())
		r.Get("/auth/oidc/{idpId}/callback", oidcHandler.Callback)

		// OpenAPI Generated Routes (Strict Server Mode)
		restapi.HandlerFromMux(strictHandler, r)
	})

	// UI Route (Must be the last route registered so it catches all non-API paths)
	router.Handle("/*", ui.Handler(cfg.DevUIProxy))

	address := fmt.Sprintf(":%d", cfg.Port)
	listener, err := net.Listen("tcp", address)
	if err != nil {
		log.Fatalf("Server failed to start: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// A standalone engine has the worker in it. In a cluster it is separate.
	var working sync.WaitGroup
	if cfg.Deployment == config.Standalone {
		working.Go(func() { worker.New(jobController).Run(ctx) })
	}

	server := &http.Server{Handler: router}
	go func() {
		<-ctx.Done()
		stop() // a second Ctrl+C doesn't wait
		log.Println("stopping")
		server.Close()
	}()
	log.Printf("Server listening on %s", address)
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("Server failed: %v", err)
	}
	// The jobs write how far they came, so the stores close after them.
	working.Wait()
}

// HealthHandler godoc
// @Summary      Health Check
// @Description  Check if the core is running
// @Produce      json
// @Success      200  {object}  map[string]string
// @Router       /health [get]
func HealthHandler(w http.ResponseWriter, r *http.Request) {
	json.NewEncoder(w).Encode(map[string]string{"message": "Platrium Engine is running"})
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
