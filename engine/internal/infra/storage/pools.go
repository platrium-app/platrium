package storage

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	nanoid "github.com/matoous/go-nanoid/v2"
	"golang.org/x/sync/errgroup"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/fsops"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/db/ent/storagepool"
	"platrium/internal/infra/db/ent/tenantstorage"
	"platrium/internal/infra/db/schema"
)

// Backends are in pools. The files of a tenant are only in backends of its pool, except while
// they move there. Chunks that tenants share are in the default pool.

// DefaultPool is the ID of the pool that everything is in that has no other one. It isn't in
// the database.
const DefaultPool = "default"

// lateUploads is how long uploads to a disk may go on that began before the files of a tenant
// moved. Those to other storage have a known end.
const lateUploads = uploadSessionTTL + uploadsMargin

// Strategy says which backends of a pool get its new files. Those that are full, disabled or
// can't be reached are left out.
type Strategy string

const (
	// Fill takes the oldest one until it is full.
	Fill Strategy = "fill"
	// RoundRobin spreads the chunks evenly over all of them. Each is still in one place only.
	RoundRobin Strategy = "round_robin"
)

// Pool is a group of backends.
type Pool struct {
	ID string
	// Name is empty for the default pool.
	Name     string
	Strategy Strategy
}

// Pools returns the default pool, and then all others by name.
func (b *Backends) Pools(ctx context.Context) ([]Pool, error) {
	rows, err := b.db.StoragePool.Query().Order(storagepool.ByName(), storagepool.ByID()).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to read the storage pools: %w", err)
	}
	c, err := b.db.Cluster.Query().Only(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to read the strategy of the default storage pool: %w", err)
	}
	out := []Pool{{ID: DefaultPool, Strategy: Strategy(c.StorageStrategy)}}
	for _, r := range rows {
		out = append(out, NewPool(r))
	}
	return out, nil
}

// NewPool returns a pool that is in the database.
func NewPool(r *ent.StoragePool) Pool { return Pool{r.ID, r.Name, Strategy(r.Strategy)} }

// poolID checks the ID of a pool, and returns it as it is in the database. That is nil for the
// default pool.
func (b *Backends) poolID(ctx context.Context, id string) (*string, error) {
	if id == "" || id == DefaultPool {
		return nil, nil
	}
	if there, err := b.db.StoragePool.Query().Where(storagepool.ID(id)).Exist(ctx); err != nil {
		return nil, err
	} else if !there {
		return nil, fmt.Errorf("%w: storage pool %q", apperr.ErrNotFound, id)
	}
	return &id, nil
}

// poolOf is empty for the default pool.
func poolOf(r *ent.StorageBackend) string { return orEmpty(r.PoolID) }

func poolOfTenant(t *ent.TenantStorage) string { return orEmpty(t.PoolID) }

func orEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// poolOfOwner is Manager.PoolOf.
func (b *Backends) poolOfOwner(ctx context.Context, tenantID string) (string, error) {
	t, err := b.db.TenantStorage.Query().Where(tenantstorage.TenantID(tenantID)).Only(ctx)
	if ent.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("failed to look which storage pool a tenant has: %w", err)
	}
	return poolOfTenant(t), nil
}

// uploadsTo returns the backends that share the new files in each pool. rows has the oldest
// first.
func (b *Backends) uploadsTo(ctx context.Context, rows []*ent.StorageBackend) (map[string][]string, error) {
	pools, err := b.Pools(ctx)
	if err != nil {
		return nil, err
	}
	all := map[string]bool{}
	for _, p := range pools {
		all[p.ID] = p.Strategy == RoundRobin
	}
	out := map[string][]string{}
	for _, r := range rows {
		pool := poolOf(r)
		if b.takesFiles(r) && (len(out[pool]) == 0 || all[cmp.Or(pool, DefaultPool)]) {
			out[pool] = append(out[pool], r.ID)
		}
	}
	return out, nil
}

// SetStrategy changes where the new files of a pool go. The others stay where they are.
func (b *Backends) SetStrategy(ctx context.Context, id string, to Strategy) (out Pool, err error) {
	err = b.db.WithTx(ctx, func(tx *ent.Tx) error {
		out = Pool{ID: DefaultPool, Strategy: to}
		var before string
		if id == DefaultPool {
			c, err := tx.Cluster.Query().Only(ctx)
			if err != nil {
				return err
			}
			before = c.StorageStrategy
			if err := tx.Cluster.UpdateOne(c).SetStorageStrategy(string(to)).Exec(ctx); err != nil {
				return err
			}
		} else {
			r, err := tx.StoragePool.Get(ctx, id)
			if ent.IsNotFound(err) {
				return fmt.Errorf("%w: storage pool %q", apperr.ErrNotFound, id)
			}
			if err != nil {
				return err
			}
			before, out.ID, out.Name = r.Strategy, r.ID, r.Name
			if err := tx.StoragePool.UpdateOne(r).SetStrategy(string(to)).Exec(ctx); err != nil {
				return err
			}
		}
		if before == string(to) {
			return nil
		}
		e := audit.Event{
			Action: audit.StoragePoolStrategy, TenantID: audit.Native, Details: audit.Details{},
			Item: audit.Party{Type: "storage_pool", ID: out.ID, Name: cmp.Or(out.Name, "Standard pool")},
		}
		e.Details.Change("strategy", before, string(to))
		audit.InTx(ctx, tx, e)
		return nil
	})
	if err == nil {
		b.Changed()
	}
	return out, err
}

// SetPool puts a backend that has no files in another pool.
func (b *Backends) SetPool(ctx context.Context, id, pool string) error {
	to, err := b.poolID(ctx, pool)
	if err != nil {
		return err
	}
	var e audit.Event
	return b.update(ctx, id, func(r *ent.StorageBackend, u *ent.StorageBackendUpdate) error {
		if orEmpty(to) == poolOf(r) {
			return nil
		}
		if ready(r) {
			if err := b.isEmpty(ctx, r); err != nil {
				return err
			}
		}
		if to == nil {
			u.ClearPoolID()
		} else {
			u.SetPoolID(*to)
		}
		e = event(audit.StoragePoolSet, r)
		e.Details.Change("pool", cmp.Or(poolOf(r), DefaultPool), cmp.Or(orEmpty(to), DefaultPool))
		return nil
	}, &e)
}

// TenantStatus is where the files of a tenant are. Tenants that always had the default pool
// have none.
type TenantStatus struct {
	TenantID, TenantName string
	Pool                 string
	Move                 *MoveStatus
}

// Tenants returns them by name.
func (b *Backends) Tenants(ctx context.Context) ([]TenantStatus, error) {
	rows, err := b.tenantRows(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TenantStatus, len(rows))
	for i, t := range rows {
		out[i] = TenantStatus{TenantID: t.TenantID, TenantName: t.Edges.Tenant.Name, Pool: cmp.Or(poolOfTenant(t), DefaultPool), Move: moveStatus(tenantRow(t))}
		if out[i].Move != nil {
			out[i].Move.To = cmp.Or(out[i].Move.To, DefaultPool)
		}
	}
	slices.SortStableFunc(out, func(x, y TenantStatus) int { return strings.Compare(x.TenantName, y.TenantName) })
	return out, nil
}

func (b *Backends) tenantRows(ctx context.Context) ([]*ent.TenantStorage, error) {
	rows, err := b.db.TenantStorage.Query().WithTenant().Order(tenantstorage.ByID()).All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to read the storage of tenants: %w", err)
	}
	return rows, nil
}

// leaving says whether files of a tenant are moving out of a pool, or may be there still.
func leaving(all []*ent.TenantStorage, pool string) bool {
	return slices.ContainsFunc(all, func(t *ent.TenantStorage) bool { return active(t.Move) && poolOfTenant(t) != pool })
}

// SetTenantPool makes a tenant use a pool, in a transaction. Its new files go there from then
// on, and TenantPoolSet has to be called afterwards so that the others follow. Whether the
// tenant may have a pool of its own is up to the caller.
func (b *Backends) SetTenantPool(ctx context.Context, tx *ent.Tx, tenantID, pool string) error {
	if pool == DefaultPool {
		pool = ""
	}
	backends, err := tx.StorageBackend.Query().All(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(backends, func(r *ent.StorageBackend) bool { return poolOf(r) == pool && b.takesFiles(r) }) {
		return fmt.Errorf("%w: the pool has no storage that is connected and enabled", apperr.ErrInvalid)
	}
	now := b.now().UTC()
	m := &schema.StorageMove{To: pool, State: string(MoveRunning), Pass: 1, Passed: now, Next: now, StartedAt: now}
	for _, r := range backends {
		if poolOf(r) == pool {
			continue
		}
		if active(r.Move) {
			return fmt.Errorf("%w: the files of a storage backend in another pool are being moved. Wait until that is done", apperr.ErrConflict)
		}
		// Links that were given out before this. All of them have ended by then.
		if until := r.UploadsUntil; until != nil && until.After(now) && (m.Until == nil || until.After(*m.Until)) {
			m.Until = until
		}
	}
	t, err := tx.TenantStorage.Query().Where(tenantstorage.TenantID(tenantID)).Only(ctx)
	if ent.IsNotFound(err) {
		if pool == "" {
			return fmt.Errorf("%w: the tenant has this pool already", apperr.ErrConflict)
		}
		err = tx.TenantStorage.Create().SetTenantID(tenantID).SetPoolID(pool).SetMove(m).Exec(ctx)
		if ent.IsConstraintError(err) {
			return errChanged
		}
		return err
	}
	if err != nil {
		return err
	}
	// The same pool again looks once more for what couldn't be read.
	if poolOfTenant(t) == pool && active(t.Move) {
		return fmt.Errorf("%w: its files are being moved there already", apperr.ErrConflict)
	}
	u := tx.TenantStorage.Update().Where(tenantstorage.ID(t.ID), tenantstorage.Version(t.Version)).AddVersion(1).SetMove(m)
	if pool == "" {
		u.ClearPoolID()
	} else {
		u.SetPoolID(pool)
	}
	if n, err := u.Save(ctx); err != nil || n == 0 {
		return cmp.Or(err, errChanged)
	}
	return nil
}

// TenantPoolSet starts to move the files of a tenant, once SetTenantPool is saved.
func (b *Backends) TenantPoolSet(ctx context.Context, tenantID string) {
	b.Changed()
	b.requestMove(ctx, MoveArgs{Tenant: tenantID})
}

// tenantMoves is the move of the files of a tenant. A pass goes through the versions that use
// shared chunks, and then through its chunks in every backend outside its pool.
type tenantMoves struct {
	*Backends
	id string
}

func tenantRow(t *ent.TenantStorage) *moveRow {
	r := &moveRow{
		of: MoveArgs{Tenant: t.TenantID}, version: t.Version, updatedAt: t.UpdatedAt, move: t.Move,
		runID: t.RunID, runningUntil: t.RunningUntil, ready: true, item: audit.Party{Type: "organization", ID: t.TenantID},
	}
	if t.Move != nil {
		r.uploadsUntil = t.Move.Until
	}
	if t.Edges.Tenant != nil {
		r.item.Name = t.Edges.Tenant.Name
	}
	return r
}

func (t tenantMoves) get(ctx context.Context) (*moveRow, error) {
	r, err := t.db.TenantStorage.Query().Where(tenantstorage.TenantID(t.id)).WithTenant().Only(ctx)
	if err != nil {
		return nil, err
	}
	return tenantRow(r), nil
}

func (t tenantMoves) claim(ctx context.Context, version int, run string, until time.Time) (int, error) {
	return t.db.TenantStorage.Update().Where(tenantstorage.TenantID(t.id), tenantstorage.Version(version)).
		SetRunID(run).SetRunningUntil(until).AddVersion(1).Save(ctx)
}

func (t tenantMoves) keep(ctx context.Context, run string, until time.Time) (int, error) {
	return t.db.TenantStorage.Update().Where(tenantstorage.TenantID(t.id), tenantstorage.RunID(run)).SetRunningUntil(until).Save(ctx)
}

func (t tenantMoves) update(ctx context.Context, change func(*moveRow) error, events ...*audit.Event) error {
	for range 10 {
		n := 0
		err := t.db.WithTx(ctx, func(tx *ent.Tx) error {
			row, err := tx.TenantStorage.Query().Where(tenantstorage.TenantID(t.id)).WithTenant().Only(ctx)
			if ent.IsNotFound(err) {
				return fmt.Errorf("%w: its files never moved", apperr.ErrNotFound)
			}
			if err != nil {
				return err
			}
			for _, e := range events {
				*e = audit.Event{}
			}
			now := tenantRow(row)
			if err := change(now); err != nil {
				return err
			}
			u := tx.TenantStorage.Update().Where(tenantstorage.TenantID(t.id), tenantstorage.Version(row.Version)).AddVersion(1).SetMove(now.move)
			if now.runID == nil {
				u.ClearRunID().ClearRunningUntil()
			}
			if n, err = u.Save(ctx); err != nil {
				return fmt.Errorf("failed to save the storage of a tenant: %w", err)
			}
			for _, e := range events {
				if n > 0 && e.Action != "" {
					audit.InTx(ctx, tx, *e)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		if n > 0 {
			t.Changed()
			return nil
		}
	}
	return errChanged
}

// outside returns the backends that the files of the tenant leave, and one that the next of them
// go to, if there is any.
func (t tenantMoves) outside(ctx context.Context, pool string) (from []string, to string, err error) {
	rows, err := t.rows(ctx)
	if err != nil {
		return nil, "", err
	}
	for _, r := range rows {
		if poolOf(r) != pool && ready(r) {
			from = append(from, r.ID)
		}
	}
	uploads, err := t.uploadsTo(ctx, rows)
	if err != nil {
		return nil, "", err
	}
	if in := uploads[pool]; len(in) > 0 {
		to = in[rand.IntN(len(in))]
	}
	return from, to, nil
}

func (t tenantMoves) some(ctx context.Context, m schema.StorageMove, did *moved) error {
	did.next, did.from, did.part, did.parts = m.Cursor, m.From, m.Part, m.Parts
	from, to, err := t.outside(ctx, m.To)
	if err != nil {
		return err
	}
	did.parts = len(from)
	if m.From == "" {
		if m.To != "" {
			if err := t.ownVersions(ctx, to, m.Cursor, did); err != nil || did.next != "" {
				return err
			}
		}
		did.next, did.part = "", 0
		if len(from) > 0 {
			did.from = from[0]
		}
		return nil
	}
	i := slices.Index(from, m.From)
	if i >= 0 {
		if err := t.moveSome(ctx, m.From, t.id, to, m, did); err != nil || did.next != "" {
			return err
		}
	}
	// One that was removed meanwhile had no files. The next pass looks again.
	did.again = did.again || i < 0
	did.from, did.part = "", i+1
	if i >= 0 && i+1 < len(from) {
		did.from = from[i+1]
	}
	return nil
}

func (t tenantMoves) late(ctx context.Context, r *moveRow) (bool, error) {
	m := r.move
	if t.now().After(m.StartedAt.Add(lateUploads)) {
		return false, nil
	}
	from, to, err := t.outside(ctx, m.To)
	if err != nil || to == "" {
		return false, err
	}
	for _, id := range from {
		if left, err := t.stillIn(ctx, id, t.id, m.Unreadable); err != nil || left {
			return left, err
		}
	}
	if m.To == "" || slices.ContainsFunc(m.Unreadable, func(id string) bool { return strings.HasSuffix(id, ":"+fsops.SharedChunks) }) {
		return false, nil
	}
	if shares, err := t.anyShared(ctx); err != nil || !shares {
		return false, err
	}
	return t.db.FileVersion.Query().Where(fileversion.TenantID(t.id), fileversion.ChunkCountGT(0), fsops.SharedManifests()).Exist(ctx)
}

// anyShared says whether tenants ever shared chunks. It saves looking through all versions.
func (t tenantMoves) anyShared(ctx context.Context) (bool, error) {
	rows, err := t.rows(ctx)
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		if poolOf(r) != "" {
			continue
		}
		if any, err := t.manager.chunkStore.AnyIn(ctx, r.ID, fsops.SharedChunks); err != nil || any {
			return any, err
		}
	}
	return false, nil
}

// ownVersions gives the tenant its own copies of shared chunks that its files use, about 100 at
// a time. A version uses them once it has all. The cursor is the ID of a version, and from which
// chunk to go on, or nothing if it is done.
func (t tenantMoves) ownVersions(ctx context.Context, to, cursor string, did *moved) error {
	if shares, err := t.anyShared(ctx); err != nil || !shares {
		did.next = ""
		return err
	}
	after, index, _ := strings.Cut(cursor, ":")
	where := fileversion.IDGT(after)
	first, _ := strconv.Atoi(index)
	if index != "" {
		where = fileversion.IDGTE(after)
	}
	versions, err := t.db.FileVersion.Query().
		Where(fileversion.TenantID(t.id), fileversion.ChunkCountGT(0), fsops.SharedManifests(), where).
		Order(fileversion.ByID()).Limit(fsops.MaxChunksPerCall).
		Select(fileversion.FieldID, fileversion.FieldManifest, fileversion.FieldThumbnail).All(ctx)
	if err != nil {
		return fmt.Errorf("failed to list versions: %w", err)
	}
	copied := 0
	for _, v := range versions {
		if v.ID != after {
			first = 0
		}
		for more := true; more; {
			n, next, done, err := t.ownVersion(ctx, v, to, first, did)
			if err != nil {
				return err
			}
			copied, first, more = copied+n, next, !done
			if did.next = v.ID + ":"; more {
				did.next += strconv.Itoa(next)
			}
			if copied >= fsops.MaxChunksPerCall {
				return nil
			}
		}
	}
	if len(versions) < fsops.MaxChunksPerCall {
		did.next = ""
	}
	return nil
}

// ownVersion copies the chunks of a version from one on that the tenant doesn't have, until it
// copied enough. It is done once it found all of them from the first one on, in one go: what was
// copied days ago may have been deleted, because no version used it.
func (t tenantMoves) ownVersion(ctx context.Context, v *ent.FileVersion, to string, first int, did *moved) (copied, next int, done bool, err error) {
	ref, err := fsops.ParseManifestRef(v.Manifest)
	if err != nil {
		return 0, 0, false, fmt.Errorf("version %s: %w", v.ID, err)
	}
	for at := first; at < ref.Chunks(); at += fsops.MaxChunksPerCall {
		shared, err := t.Manifests.Chunks(ctx, ref, at, fsops.MaxChunksPerCall)
		if err != nil {
			return copied, at, false, fmt.Errorf("version %s: %w", v.ID, err)
		}
		// Also the shared ones, because a download may go on for a while.
		n, ok, err := t.ownChunks(ctx, shared, to, did)
		if copied += n; err != nil || !ok {
			return copied, at, !ok && err == nil, err
		}
		if copied >= fsops.MaxChunksPerCall {
			return copied, at + fsops.MaxChunksPerCall, false, nil
		}
	}
	if first > 0 {
		return copied, 0, false, nil
	}
	thumbnail := fileversion.ThumbnailIsNil()
	if v.Thumbnail != nil {
		thumbnail = fileversion.Thumbnail(*v.Thumbnail)
		if hash := *v.Thumbnail; hash != "" {
			n, ok, err := t.ownChunks(ctx, []fsops.ChunkID{{Hash: hash, Owner: ref.Owner()}}, to, did)
			if copied += n; err != nil || !ok {
				return copied, 0, !ok && err == nil, err
			}
		}
	}
	own, err := ref.OwnedBy(t.id)
	if err != nil {
		return copied, 0, false, err
	}
	err = t.db.FileVersion.Update().Where(fileversion.ID(v.ID), fileversion.Manifest(v.Manifest), thumbnail).SetManifest(own.Bytes()).Exec(ctx)
	if err != nil {
		return copied, 0, false, fmt.Errorf("failed to save a version: %w", err)
	}
	did.again = true // somebody may have copied the version just before, or given it a thumbnail
	return copied, 0, true, nil
}

// ownChunks copies shared chunks that the tenant doesn't have yet. ok is false if some can't be
// read.
func (t tenantMoves) ownChunks(ctx context.Context, shared []fsops.ChunkID, to string, did *moved) (copied int, ok bool, err error) {
	hashes := make([]string, len(shared))
	for i, id := range shared {
		hashes[i] = id.Hash
	}
	slices.Sort(hashes)
	hashes = slices.Compact(hashes)
	chunks := t.manager.chunkStore
	theirs, err := chunks.ReferenceExistingChunks(ctx, fsops.ChunkIDs(fsops.SharedChunks, hashes))
	if err != nil {
		return 0, false, err
	}
	own, err := chunks.ReferenceExistingChunks(ctx, fsops.ChunkIDs(t.id, hashes))
	if err != nil {
		return 0, false, err
	}
	var missing []fsops.ChunkID
	ok = true
	for _, hash := range hashes {
		if meta := own[fsops.ChunkID{Hash: hash, Owner: t.id}]; meta != nil && meta.State == fsops.ChunkStateValidated {
			continue
		}
		id := fsops.ChunkID{Hash: hash, Owner: fsops.SharedChunks}
		if meta := theirs[id]; meta == nil || meta.State != fsops.ChunkStateValidated {
			ok, did.bad = false, append(did.bad, id.String())
			continue
		}
		missing = append(missing, id)
	}
	if len(missing) == 0 {
		return 0, ok, nil
	}
	dest, err := t.destination(ctx, to)
	if err != nil {
		return 0, ok, err
	}
	urls, err := t.manager.GenerateChunkDownloadURLs(ctx, missing)
	if err != nil {
		return 0, ok, fmt.Errorf("failed to read files: %w", err)
	}
	var mu sync.Mutex
	group, copying := errgroup.WithContext(ctx)
	group.SetLimit(moveAtOnce)
	for _, id := range missing {
		group.Go(func() error {
			source, err := t.manager.backend(copying, theirs[id].StorageBackend)
			if err != nil {
				return err
			}
			data, err := source.fetch(copying, theirs[id].Copy(id), urls[id].URL)
			if errors.Is(err, ErrUnreadable) {
				log.Printf("storage: the chunk %s can't be copied for the tenant %s: %v", id, t.id, err)
				mu.Lock()
				defer mu.Unlock()
				ok, did.bad = false, append(did.bad, id.String())
				return nil
			}
			if err != nil {
				return fmt.Errorf("failed to read a file: %w", err)
			}
			c := fsops.ChunkCopy{ChunkID: fsops.ChunkID{Hash: id.Hash, Owner: t.id}, WriteID: nanoid.Must(), BackendID: to}
			if err := dest.store(copying, c, data); err != nil {
				return fmt.Errorf("failed to write a file to the other storage: %w", err)
			}
			// Some storage reports it only later. Not with copying, as in copyChunks.
			unused, err := chunks.AddValidatedChunks(ctx, []fsops.ChunkCopy{c})
			if err := errors.Join(err, t.manager.DeleteChunks(ctx, unused)); err != nil {
				return err
			}
			mu.Lock()
			defer mu.Unlock()
			copied++
			did.add("", len(data))
			return nil
		})
	}
	err = group.Wait()
	return copied, ok, err
}
