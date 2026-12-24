// Package cluster makes sure that an engine and the stores it is connected to
// belong together, and knows how far the installation is set up.
//
// The first engine makes up a random ID and saves it in the SQL database and in
// the key-value store. Every later start compares the two, so an engine that was
// pointed at the wrong database, or at an emptied key-value store, stops before
// it can do harm.
package cluster

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync/atomic"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"

	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	entcluster "platrium/internal/infra/db/ent/cluster"
	"platrium/internal/infra/db/ent/tenant"
	"platrium/internal/infra/kvstore"
)

// State is how far an installation is set up.
type State string

const (
	// SettingUp means that an engine is writing the ID.
	SettingUp State = "setting_up"
	// WaitingForAdmin means that everything works, but nobody can sign in yet.
	WaitingForAdmin State = "waiting_for_admin"
	// Ready is the normal state, for good.
	Ready State = "ready"
)

// The deployment types, as in PLATRIUM_DEPLOYMENT_TYPE.
const (
	Standalone = "standalone"
	Clustered  = "cluster"
)

// ErrReady means that the installation has an administrator already.
var ErrReady = errors.New("this server is set up already")

const (
	// setupLease is how long an engine may take to write the ID before another one
	// takes over.
	setupLease = 30 * time.Second
	setupPoll  = 250 * time.Millisecond
)

// clusterIDKey is where the key-value store keeps the ID.
var clusterIDKey = kvstore.Key{Namespace: kvstore.NSInstanceConfig, ID: "cluster_id"}

// Settings are what every engine of an installation must agree on.
type Settings struct {
	DeploymentType string
	// KeyFingerprint identifies PLATRIUM_SECRET_KEY.
	KeyFingerprint string
}

// Cluster is the installation that this process belongs to.
type Cluster struct {
	ID string
	// FeedEpoch is part of every token of the change feed. Tokens from before the
	// database was restored have another one.
	FeedEpoch string

	db    *db.DB
	kv    kvstore.KVStore
	ready atomic.Bool
}

// Join checks that the database, the key-value store and the settings belong to
// one installation. If there is none yet, it sets one up. Any number of engines
// may do this at once.
func Join(ctx context.Context, d *db.DB, kv kvstore.KVStore, s Settings) (*Cluster, error) {
	j := joiner{db: d, kv: kv, settings: s, lease: setupLease, poll: setupPoll, now: time.Now}
	return j.join(ctx)
}

type joiner struct {
	db          *db.DB
	kv          kvstore.KVStore
	settings    Settings
	lease, poll time.Duration
	now         func() time.Time
}

func (j *joiner) join(ctx context.Context) (*Cluster, error) {
	for waiting := false; ; {
		// In this order: the ID is in the key-value store before the state says so.
		row, err := load(ctx, j.db)
		if err != nil {
			return nil, err
		}
		kvID, err := j.kvID(ctx)
		if err != nil {
			return nil, err
		}

		switch {
		case row == nil && kvID != "":
			// Unless another engine wrote both since we looked.
			if row, err = load(ctx, j.db); err != nil {
				return nil, err
			}
			if row != nil {
				continue
			}
			return nil, fmt.Errorf("the key-value store belongs to installation %s, but the database is empty. "+
				"Check DB_DSN: it probably names another database, or one that was reset", kvID)

		case row == nil:
			if err := j.begin(ctx); err != nil {
				return nil, err
			}

		case State(row.State) == SettingUp:
			until := j.now()
			if row.SetupUntil != nil {
				until = *row.SetupUntil
			}
			if j.now().Before(until) {
				if !waiting {
					waiting = true
					log.Println("cluster: another engine is setting up this installation, waiting for it")
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(j.poll):
				}
				continue
			}
			if err := j.takeOver(ctx, row); err != nil {
				return nil, err
			}

		default:
			return j.check(ctx, row, kvID)
		}
	}
}

// check compares what this engine is connected to with what the database says.
func (j *joiner) check(ctx context.Context, row *ent.Cluster, kvID string) (*Cluster, error) {
	switch {
	case kvID == "":
		return nil, fmt.Errorf("the database belongs to installation %s, but the key-value store is empty. "+
			"Check its settings: it probably is another store, or one that was reset", row.ID)
	case kvID != row.ID:
		return nil, fmt.Errorf("the database belongs to installation %s, but the key-value store to %s. "+
			"Check the settings of both", row.ID, kvID)
	case row.KeyFingerprint != j.settings.KeyFingerprint:
		return nil, errors.New("PLATRIUM_SECRET_KEY is not the one this installation was set up with. " +
			"Use the original key: what is encrypted with it can't be read with another")
	case row.DeploymentType != j.settings.DeploymentType:
		if err := j.changeType(ctx, row); err != nil {
			return nil, err
		}
	}
	epoch, err := j.feedEpoch(ctx, row)
	if err != nil {
		return nil, err
	}
	c := &Cluster{ID: row.ID, FeedEpoch: epoch, db: j.db, kv: j.kv}
	c.ready.Store(State(row.State) == Ready)
	return c, nil
}

// feedEpoch returns the epoch of the change feed, and chooses one if there is none.
func (j *joiner) feedEpoch(ctx context.Context, row *ent.Cluster) (string, error) {
	if row.FeedEpoch != nil {
		return *row.FeedEpoch, nil
	}
	// Of engines that do this at once, the first one decides.
	err := j.db.Cluster.Update().Where(entcluster.ID(row.ID), entcluster.FeedEpochIsNil()).
		SetFeedEpoch(nanoid.Must()).Exec(ctx)
	if err != nil {
		return "", fmt.Errorf("failed to save the epoch of the change feed: %w", err)
	}
	if row, err = load(ctx, j.db); err != nil {
		return "", err
	}
	if row == nil || row.FeedEpoch == nil {
		return "", errors.New("the epoch of the change feed was cleared while this engine started, start it again")
	}
	return *row.FeedEpoch, nil
}

// changeType turns a standalone installation into a cluster. The settings were
// checked before, so everything this engine uses can be shared, and the IDs show
// that it still is the same data. Going back isn't possible: nothing here knows
// whether the other engines are gone.
func (j *joiner) changeType(ctx context.Context, row *ent.Cluster) error {
	if row.DeploymentType != Standalone || j.settings.DeploymentType != Clustered {
		return fmt.Errorf("this installation runs with PLATRIUM_DEPLOYMENT_TYPE=%s, and that can't be changed to %s",
			row.DeploymentType, j.settings.DeploymentType)
	}
	// Engines that do this at once all write the same.
	if err := j.db.Cluster.UpdateOneID(row.ID).SetDeploymentType(Clustered).Exec(ctx); err != nil {
		return fmt.Errorf("failed to save the deployment type: %w", err)
	}
	log.Println("cluster: this standalone installation is a cluster from now on")
	return nil
}

// begin starts a new installation. If another engine was faster, it does nothing.
func (j *joiner) begin(ctx context.Context) error {
	id := nanoid.Must()
	err := j.db.Cluster.Create().
		SetID(id).
		SetSlot(1).
		SetState(string(SettingUp)).
		SetSetupUntil(j.now().Add(j.lease).UTC()).
		SetDeploymentType(j.settings.DeploymentType).
		SetKeyFingerprint(j.settings.KeyFingerprint).
		Exec(ctx)
	if ent.IsConstraintError(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to save the cluster ID: %w", err)
	}
	log.Printf("cluster: setting up a new installation, %s", id)
	return j.finish(ctx, id)
}

// takeOver continues for an engine that crashed. If another one was faster, it
// does nothing.
func (j *joiner) takeOver(ctx context.Context, row *ent.Cluster) error {
	same := entcluster.SetupUntilIsNil()
	if row.SetupUntil != nil {
		same = entcluster.SetupUntil(*row.SetupUntil)
	}
	n, err := j.db.Cluster.Update().
		Where(entcluster.ID(row.ID), entcluster.State(string(SettingUp)), same).
		SetSetupUntil(j.now().Add(j.lease).UTC()).
		Save(ctx)
	if err != nil {
		return fmt.Errorf("failed to take over the setup: %w", err)
	}
	if n == 0 {
		return nil
	}
	log.Println("cluster: an earlier setup did not finish, continuing it")
	return j.finish(ctx, row.ID)
}

// finish does what is left after the ID is in the database. Doing it twice is
// harmless.
func (j *joiner) finish(ctx context.Context, id string) error {
	var other string
	err := j.kv.WriteTx(ctx, func(tx kvstore.Tx) error {
		other = ""
		raw, err := tx.Get(clusterIDKey)
		switch {
		case errors.Is(err, kvstore.ErrNotFound):
			return tx.Set(clusterIDKey, []byte(id))
		case err != nil:
			return err
		case string(raw) != id:
			other = string(raw)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to save the cluster ID in the key-value store: %w", err)
	}
	if other != "" {
		return fmt.Errorf("the database belongs to installation %s, but the key-value store to %s. "+
			"Check the settings of both", id, other)
	}

	// The native tenant administers the installation, and only onboarding creates
	// it. A database from before there was a cluster ID may have it already.
	state := WaitingForAdmin
	if used, err := j.db.Tenant.Query().Where(tenant.NativeSlotNotNil()).Exist(ctx); err != nil {
		return fmt.Errorf("failed to look for the native tenant: %w", err)
	} else if used {
		state = Ready
	}
	err = j.db.Cluster.Update().
		Where(entcluster.ID(id), entcluster.State(string(SettingUp))).
		SetState(string(state)).
		ClearSetupUntil().
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to finish the setup: %w", err)
	}
	return nil
}

func (j *joiner) kvID(ctx context.Context) (string, error) {
	id, err := readKV(ctx, j.kv, clusterIDKey)
	if err != nil {
		return "", fmt.Errorf("failed to read the cluster ID from the key-value store: %w", err)
	}
	return id, nil
}

// load returns the row, or nil if there is none.
func load(ctx context.Context, d *db.DB) (*ent.Cluster, error) {
	row, err := d.Cluster.Query().Only(ctx)
	if ent.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the cluster ID: %w", err)
	}
	return row, nil
}

// readKV returns a value, or an empty string if there is none.
func readKV(ctx context.Context, kv kvstore.KVStore, key kvstore.Key) (string, error) {
	var out string
	err := kv.ReadTx(ctx, func(tx kvstore.Tx) error {
		raw, err := tx.Get(key)
		if errors.Is(err, kvstore.ErrNotFound) {
			return nil
		}
		out = string(raw)
		return err
	})
	return out, err
}

// Ready says whether the installation has an administrator. Once it does, the
// answer costs nothing.
func (c *Cluster) Ready(ctx context.Context) (bool, error) {
	if c.ready.Load() {
		return true, nil
	}
	row, err := load(ctx, c.db)
	if err != nil {
		return false, err
	}
	if row == nil || State(row.State) != Ready {
		return false, nil
	}
	c.ready.Store(true)
	return true, nil
}

// MakeReady runs create, which adds the first administrator, and marks the
// installation as ready, both in one transaction. Only one call ever succeeds:
// the others get ErrReady, however close together they are.
func (c *Cluster) MakeReady(ctx context.Context, create func(tx *ent.Tx) error) error {
	err := c.db.WithTx(ctx, func(tx *ent.Tx) error {
		q := tx.Cluster.Query().Where(entcluster.ID(c.ID))
		if c.db.RowLocks() {
			q = q.ForUpdate()
		}
		row, err := q.Only(ctx)
		if err != nil {
			return fmt.Errorf("failed to lock the cluster: %w", err)
		}
		if State(row.State) != WaitingForAdmin {
			return ErrReady
		}
		if err := create(tx); err != nil {
			return err
		}
		return tx.Cluster.UpdateOneID(c.ID).SetState(string(Ready)).Exec(ctx)
	})
	if err != nil {
		return err
	}
	c.ready.Store(true)
	return nil
}
