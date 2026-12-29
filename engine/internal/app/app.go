// Package app puts together what every process of Platrium works with: its settings, the
// stores, and what is built on them. The engine adds the API, and the worker runs the jobs.
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"platrium/internal/audit"
	"platrium/internal/authz"
	"platrium/internal/authz/sqlauthz"
	"platrium/internal/cluster"
	"platrium/internal/config"
	"platrium/internal/connectors/redis"
	"platrium/internal/fsops"
	"platrium/internal/infra/db"
	"platrium/internal/infra/devicepush"
	"platrium/internal/infra/kvstore"
	"platrium/internal/infra/livebus"
	"platrium/internal/infra/queue"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/telemetry"
	"platrium/internal/notifications"
	"platrium/internal/secrets"
	"platrium/internal/worker"
	"platrium/internal/worker/jobs"
)

// App is a running process of an installation.
type App struct {
	Config       config.Config
	Keys         *secrets.Keyring
	DB           *db.DB
	KV           kvstore.KVStore
	Redis        redis.UniversalClient // nil without REDIS_URL
	Installation *cluster.Cluster

	Queues    *queue.Controller
	Broker    *notifications.Broker
	Pushes    bool // whether this server sends push notifications
	Chunks    *fsops.ChunkStore
	Manifests *fsops.ManifestStore
	Storage   *storage.Manager
	Backends  *storage.Backends
	Authz     authz.Authorizer
	FSOps     *fsops.FSOps
	Jobs      *worker.JobController
	// Audit records what people do. It is nil if the edition has no audit log.
	Audit *audit.Log

	service       string
	stopReporting func()
}

// Extension is what an edition adds to every process.
type Extension struct {
	Groups []worker.Group
	// Recorder is where the events of the audit log go, or nil.
	Recorder audit.Recorder
	// Start is called when everything else is there, or nil.
	Start func(context.Context) error
}

// Settings reads the settings. If they are wrong, or somebody only asked for --help, it
// says so and ends the process.
func Settings() config.Config {
	if slices.Contains(os.Args[1:], "--help") {
		fmt.Print(config.Usage())
		os.Exit(0)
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
	return cfg
}

// Start connects to the stores, joins the installation, and opens its storage. service is
// what kind of process this is, and extend is what the edition adds, or nil. It is called once
// the stores and queues are there. After an error, the process has to end.
func Start(ctx context.Context, cfg config.Config, service string, extend func(*App) Extension) (*App, error) {
	a := &App{Config: cfg, Keys: secrets.New(cfg.Secrets.Key), service: service}
	var err error
	if a.KV, err = kvstore.Open(ctx, cfg.KV); err != nil {
		return nil, fmt.Errorf("failed to open the key-value store: %w", err)
	}
	if a.DB, err = db.Open(ctx, cfg.DB); err != nil {
		return nil, fmt.Errorf("failed to open the database: %w", err)
	}
	if cfg.Redis.URL != "" {
		if a.Redis, err = redisconn.Open(ctx, cfg.Redis.URL); err != nil {
			return nil, err
		}
	}

	// Apart from missing tables, nothing is written before this process is known to be
	// in the right place.
	a.Installation, err = cluster.Join(ctx, a.DB, a.KV, cluster.Settings{
		DeploymentType: string(cfg.Deployment), KeyFingerprint: a.Keys.Fingerprint(),
	})
	if err != nil {
		return nil, fmt.Errorf("this process can't join the installation: %w", err)
	}

	if a.stopReporting, err = telemetry.Start(ctx, cfg.Telemetry, service, a.Installation.ID); err != nil {
		return nil, fmt.Errorf("failed to set up OpenTelemetry: %w", err)
	}
	a.measureProcess()

	clustered := cfg.Deployment == config.Cluster
	if a.Queues, err = queue.NewController(ctx, a.DB, a.Keys, a.Installation.ID, cfg.Queue.Backends(clustered)); err != nil {
		return nil, fmt.Errorf("failed to open the queues: %w", err)
	}
	bus, err := livebus.Open(ctx, cfg.Live, a.Installation.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to open the live bus: %w", err)
	}
	pusher, err := devicepush.Open(ctx, cfg.Push)
	if err != nil {
		return nil, fmt.Errorf("failed to set up push notifications: %w", err)
	}
	a.Pushes = pusher != nil

	// Files
	a.Chunks, a.Manifests = fsops.NewChunkStore(a.KV), fsops.NewManifestStore(a.KV)
	a.Storage = storage.NewManager(a.Chunks, a.Queues)
	attachedFS := storage.AttachedFS{
		Store: storage.NewAttachedFSStore(a.KV), Queues: a.Queues, AppURL: cfg.AppURL, Keys: a.Keys, Disks: a.Installation, Clustered: clustered,
	}
	a.Backends = storage.NewBackends(a.DB, a.Storage, a.Keys,
		attachedFS.Type(), storage.S3{Queues: a.Queues, AppURL: cfg.AppURL}.Type(),
		storage.GenericStore{Queues: a.Queues, AppURL: cfg.AppURL}.Type())
	a.Backends.AppURL, a.Backends.Manifests = cfg.AppURL, a.Manifests
	a.Authz = sqlauthz.New(a.DB)
	a.FSOps = fsops.NewFSOps(a.DB, a.Manifests, a.Authz)
	a.FSOps.ChunkStore = a.Chunks
	a.FSOps.TrashRetention = cfg.Trash.Retention()
	a.FSOps.FeedEpoch = a.Installation.FeedEpoch

	var extension Extension
	if extend != nil {
		extension = extend(a)
	}
	a.Audit = audit.New(extension.Recorder)

	// Background jobs
	groups := jobs.All(jobs.Deps{
		DB: a.DB, FSOps: a.FSOps, Manifests: a.Manifests, Chunks: a.Chunks, Storage: a.Storage, Backends: a.Backends,
		Devices: notifications.NewDevices(a.DB, nil), Push: pusher,
	})
	a.Jobs, err = worker.NewJobController(a.DB, a.Queues, append(groups, extension.Groups...))
	if err != nil {
		return nil, fmt.Errorf("failed to set up the background jobs: %w", err)
	}

	// Notifications
	var requestPush func(context.Context, notifications.Message) error
	if a.Pushes {
		requestPush = func(ctx context.Context, m notifications.Message) error { return a.Jobs.Request(ctx, m) }
	}
	a.Broker = notifications.NewBroker(bus, requestPush)
	if err := a.Broker.Start(ctx); err != nil {
		return nil, fmt.Errorf("failed to listen to the live bus: %w", err)
	}

	// What leads to what
	a.DB.DriveChanged = func(driveID string, generation int64) {
		a.Broker.Publish(&notifications.DriveChanged{DriveID: driveID, Generation: generation})
	}
	a.FSOps.VersionAdded = func(ctx context.Context, fileID string) {
		// If this is lost, the next save of the file asks again.
		if err := a.Jobs.Request(ctx, jobs.ThinVersionsArgs{FileID: fileID}); err != nil {
			log.Printf("failed to request the thinning of versions: %v", err)
		}
	}
	a.FSOps.ThumbnailsWanted = func(ctx context.Context, versionIDs []string) {
		ctx = context.WithoutCancel(ctx)
		go func() { // an upload of many files doesn't wait for this
			for _, id := range versionIDs {
				// If this is lost, find_missing_thumbnails asks again.
				if err := a.Jobs.Request(ctx, jobs.MakeThumbnailArgs{VersionID: id}); err != nil {
					log.Printf("failed to request thumbnails: %v", err)
					return
				}
			}
		}()
	}
	a.FSOps.DeletedForever = func(ctx context.Context) {
		// If this is lost, it is purged within the hour.
		if err := a.Jobs.Request(ctx, jobs.PurgeExpiredTrashArgs{}); err != nil {
			log.Printf("failed to request the purge of the trash: %v", err)
		}
	}
	a.Backends.Changed = func() { a.Broker.Publish(notifications.StorageChanged{}) }
	a.Backends.Request = func(ctx context.Context, args storage.ProvisionArgs) error { return a.Jobs.Request(ctx, args) }
	a.Backends.RequestMove = func(ctx context.Context, args storage.MoveArgs) error { return a.Jobs.Request(ctx, args) }

	if extension.Start != nil {
		if err := extension.Start(ctx); err != nil {
			return nil, err
		}
	}
	ctx = a.Audit.Background(ctx)
	if !clustered {
		// A cluster has no disk that all of it could use, so an administrator adds storage.
		if err := a.Backends.EnsureFirst(ctx, cfg.Storage); err != nil {
			return nil, fmt.Errorf("failed to set up the storage: %w", err)
		}
	}
	if err := a.Backends.Start(ctx, a.Broker.Follow([]string{notifications.StorageTopic}).Changed()); err != nil {
		return nil, fmt.Errorf("failed to open the storage: %w", err)
	}
	a.recordStart(ctx)
	return a, nil
}

// Close closes the stores.
func (a *App) Close() {
	defer a.stopReporting() // last, so that everything is in the last report
	audit.Note(a.Audit.Background(context.Background()), a.lifecycle(audit.ServerStopped))
	if err := errors.Join(a.DB.Close(), a.KV.Close()); err != nil {
		log.Printf("failed to close the stores: %v", err)
	}
}

// checkTimeout is how long a store may take to answer.
const checkTimeout = 2 * time.Second

// Unreachable asks the stores for an answer, and returns why each of those that gave none
// didn't, by what it is.
func (a *App) Unreachable(ctx context.Context) map[string]error {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	checks := map[string]func(context.Context) error{
		"database": a.DB.Ping, "key_value_store": func(ctx context.Context) error { return kvstore.Ping(ctx, a.KV) },
	}
	if a.Redis != nil {
		checks["redis"] = func(ctx context.Context) error { return a.Redis.Ping(ctx).Err() }
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	problems := map[string]error{}
	for name, check := range checks {
		wg.Go(func() {
			if err := check(ctx); err != nil {
				mu.Lock()
				defer mu.Unlock()
				problems[name] = err
			}
		})
	}
	wg.Wait()
	return problems
}
