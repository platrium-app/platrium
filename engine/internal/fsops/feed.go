package fsops

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"entgo.io/ent/dialect/sql"

	"platrium/internal/authz"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/deleteditem"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/user"
)

// The change feed.
//
// A client that keeps a copy of a tree asks what changed since it last looked. There
// is no log of events. Every item remembers the drive's generation in which it last
// changed (see db.ChangeDrive), so the feed is the items with a newer one, as they
// are now. What the client can't reach any more comes as nothing but its ID.
//
// Access is checked when the feed is read. So one rule covers deleting, unsharing and
// moving something to where the client can't see it, and nobody has to remember who
// could see what.

const (
	// DefaultFeedRetention is how long the feed remembers what was deleted for good.
	DefaultFeedRetention = 90 * 24 * time.Hour
	// MaxFeedPage is the most changes in one page of the feed.
	MaxFeedPage = 1000
	// trimBatch bounds how many rows one transaction of TrimFeed deletes.
	trimBatch = 1000
)

// ErrTokenExpired means that the feed can't say what changed since a token. The
// client has to list everything again.
var ErrTokenExpired = errors.New("this token is too old, list everything again")

// FeedRoot is a drive, or an item shared by itself, that a client can keep a copy of.
type FeedRoot struct {
	Item *DriveItemRecord
	// Token stands for the root as it is now. It is the same as long as nothing
	// changed.
	Token string
	// Generation is the drive's at that time.
	Generation int64
}

// FeedEntry is one item that changed.
type FeedEntry struct {
	ItemID string
	// Item is nil if the item isn't there any more, for this client. Then nothing
	// that was in it is either.
	Item *DriveItemRecord
	// Relist is true if everything in the item has to be listed again, because it was
	// moved, or because who can reach it changed.
	Relist bool
}

// FeedPage is a page of changes.
type FeedPage struct {
	Entries []FeedEntry
	// Next is the token to go on from.
	Next string
	// More is true if there are more changes already.
	More bool
	// DriveID is the drive that the root is in, and Generation up to which one of its
	// generations the client knows everything after the last page.
	DriveID    string
	Generation int64
}

// feedToken says how far a client has read. Two tokens are equal if there is nothing
// new between them, so nothing in here may depend on when it was made.
//
// It isn't signed. Permissions are checked on every read, so a made-up token only
// gives its maker a wrong picture.
type feedToken struct {
	Epoch string `json:"e"`
	Root  string `json:"r"`
	User  string `json:"u"`
	accessState
	// Ended is when the latest of the user's grants ended by itself, in microseconds.
	Ended int64 `json:"x"`
	// From is the generation up to which the client knew everything when it began to
	// read. It stays the same from page to page.
	From int64 `json:"f"`
	// Generation and After are the last change that was read. After is empty once
	// every change of that generation was.
	Generation int64  `json:"g"`
	After      string `json:"i"`
}

// accessState is what changes when access may have changed anywhere.
type accessState struct {
	// Seq is the user's access_seq.
	Seq int64 `json:"a"`
	// Public is whether the tenant allows public sharing.
	Public bool `json:"p"`
}

func (t feedToken) String() string {
	raw, err := json.Marshal(t)
	if err != nil {
		panic(err) // it only has strings and numbers
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func parseFeedToken(s string) (t feedToken, err error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err == nil {
		err = json.Unmarshal(raw, &t)
	}
	if err != nil || t.From < 0 || t.Generation < t.From {
		return t, fmt.Errorf("%w: this is not a token of the change feed", ErrInvalid)
	}
	return t, nil
}

// feedAccess returns the principal with the groups they are in now, and what a token
// has to say about that. The state is read first. If a group changes in between, the
// token is too old rather than too new, and the client lists again.
func (f *FSOps) feedAccess(ctx context.Context, p authz.Principal) (authz.Principal, accessState, error) {
	if err := RequireActor(p); err != nil {
		return p, accessState{}, err
	}
	u, err := f.db.User.Query().
		Where(user.ID(p.UserID), user.TenantID(p.TenantID)).
		Select(user.FieldAccessSeq).
		Only(ctx)
	if err != nil {
		return p, accessState{}, fmt.Errorf("failed to load user: %w", err)
	}
	t, err := f.db.Tenant.Get(ctx, p.TenantID)
	if err != nil {
		return p, accessState{}, fmt.Errorf("failed to load tenant: %w", err)
	}
	p, err = f.authz.Principal(ctx, p.TenantID, p.UserID)
	return p, accessState{Seq: u.AccessSeq, Public: t.AllowPublicSharing}, err
}

// FeedRoots lists the drives a user can open and the items shared with them, each with
// a token for how it is now.
func (f *FSOps) FeedRoots(ctx context.Context, p authz.Principal) ([]FeedRoot, error) {
	p, access, err := f.feedAccess(ctx, p)
	if err != nil {
		return nil, err
	}
	drives, err := f.GetUserDrives(ctx, p)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, d := range drives {
		ids = append(ids, d.ID)
	}
	for after := ""; ; {
		shared, err := f.authz.SharedWithMe(ctx, p, sharedPage, after)
		if err != nil {
			return nil, err
		}
		for _, s := range shared {
			if !slices.Contains(ids[:len(drives)], s.ItemID) { // a shared drive is shared too
				ids = append(ids, s.ItemID)
			}
		}
		if len(shared) < sharedPage {
			break
		}
		after = shared[len(shared)-1].ItemID
	}

	// The generations are read before the items. An item that changes in between then
	// comes again as a change, instead of being old with a new token.
	seen := map[string]bool{}
	var driveIDs []string
	for chunk := range slices.Chunk(ids, listBatch) {
		in, err := f.db.DriveItem.Query().Where(driveitem.IDIn(chunk...)).Select(driveitem.FieldDriveID).Strings(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to load the drives of the roots: %w", err)
		}
		for _, id := range in {
			if !seen[id] {
				seen[id] = true
				driveIDs = append(driveIDs, id)
			}
		}
	}
	generations, ended := map[string]int64{}, map[string]int64{}
	for chunk := range slices.Chunk(driveIDs, listBatch) {
		rows, err := f.db.Drive.Query().Where(drive.IDIn(chunk...)).Select(drive.FieldID, drive.FieldGeneration).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to load drives: %w", err)
		}
		for _, d := range rows {
			generations[d.ID] = d.Generation
		}
		grants, err := f.authz.EndedGrants(ctx, p, chunk, time.Now())
		if err != nil {
			return nil, err
		}
		for _, g := range grants {
			ended[g.DriveID] = max(ended[g.DriveID], g.At.UnixMicro())
		}
	}
	var roots []FeedRoot
	for chunk := range slices.Chunk(ids, listBatch) {
		items, err := f.GetItems(ctx, p, chunk)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			gen := generations[it.DriveID]
			roots = append(roots, FeedRoot{Item: it, Generation: gen, Token: feedToken{
				Epoch: f.FeedEpoch, Root: it.ID, User: p.UserID, accessState: access,
				Ended: ended[it.DriveID], From: gen, Generation: gen,
			}.String()})
		}
	}
	return roots, nil
}

// sharedPage is how many shared items FeedRoots reads at once.
const sharedPage = 200

// FeedChanges returns what changed under a root since a token, oldest change first.
// Requires LIST on the root. A page can have fewer entries than limit, or none, and
// still not be the last one.
func (f *FSOps) FeedChanges(ctx context.Context, p authz.Principal, rootID, token string, limit int) (*FeedPage, error) {
	since, err := parseFeedToken(token)
	if err != nil {
		return nil, err
	}
	if since.Root != rootID || since.User != p.UserID {
		return nil, fmt.Errorf("%w: this token is for something else", ErrInvalid)
	}
	p, access, err := f.feedAccess(ctx, p)
	if err != nil {
		return nil, err
	}
	root, err := f.GetItem(ctx, p, rootID)
	if err != nil {
		return nil, err
	}
	if !root.Caps.Has(authz.CapList) {
		return nil, fmt.Errorf("%w: item requires %s", ErrForbidden, authz.CapList)
	}
	if since.Epoch != f.FeedEpoch || since.accessState != access {
		return nil, ErrTokenExpired
	}
	d, err := f.db.Drive.Get(ctx, root.DriveID)
	if err != nil {
		return nil, fmt.Errorf("failed to load drive: %w", err)
	}
	if since.Generation > d.Generation {
		return nil, ErrTokenExpired // the database is older than the token
	}

	// This also returns what has changed since the drive was read, and it comes again next
	// time. It can't be left out: an item that moved before that, and was renamed after,
	// has only the later generation. The next read would take the move for old news.
	//
	// Items first. One that is deleted for good in between has its row among the
	// deleted ones by the time those are read, with the same generation.
	limit = min(max(limit, 1), MaxFeedPage)
	items, err := f.db.DriveItem.Query().
		Where(driveitem.DriveID(d.ID), func(s *sql.Selector) { since.next(s) }).
		Order(driveitem.ByGeneration(), driveitem.ByID()).Limit(limit + 1).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list changes: %w", err)
	}
	deleted, err := f.db.DeletedItem.Query().
		Where(deleteditem.DriveID(d.ID), func(s *sql.Selector) { since.next(s) }).
		Order(deleteditem.ByGeneration(), deleteditem.ByID()).Limit(limit + 1).
		All(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list deleted items: %w", err)
	}

	type change struct {
		id         string
		generation int64
		item       *ent.DriveItem // nil if it was deleted for good
	}
	changes := make([]change, 0, len(items)+len(deleted))
	for _, r := range deleted {
		changes = append(changes, change{r.ID, r.Generation, nil})
	}
	for _, it := range items {
		if !slices.ContainsFunc(deleted, func(r *ent.DeletedItem) bool { return r.ID == it.ID }) {
			changes = append(changes, change{it.ID, it.Generation, it})
		}
	}
	slices.SortFunc(changes, func(a, b change) int {
		return cmp.Or(cmp.Compare(a.generation, b.generation), strings.Compare(a.id, b.id))
	})

	page := &FeedPage{More: len(changes) > limit, DriveID: d.ID, Generation: d.Generation}
	next := since
	if page.More {
		changes = changes[:limit]
		last := changes[limit-1]
		next.Generation, next.After = last.generation, last.id
		if last.generation > d.Generation {
			// The two queries saw different moments, so what is newer than the drive's
			// generation may have gaps.
			next.Generation, next.After = d.Generation, ""
		}
	} else {
		next.From, next.Generation, next.After = d.Generation, d.Generation, ""
	}

	// Access that ended by itself changed no row. It comes last, with the last page.
	var ended []string
	if !page.More {
		grants, err := f.authz.EndedGrants(ctx, p, []string{d.ID}, time.Now())
		if err != nil {
			return nil, err
		}
		next.Ended = 0
		for _, g := range grants {
			at := g.At.UnixMicro()
			next.Ended = max(next.Ended, at)
			if at > since.Ended {
				ended = append(ended, g.ItemID)
			}
		}
	}
	page.Next = next.String()

	ids := append([]string{rootID}, ended...)
	for _, c := range changes {
		if c.item != nil {
			ids = append(ids, c.id)
		}
	}
	view, err := f.under(ctx, p, rootID, ids)
	if err != nil {
		return nil, err
	}
	if !view.reachable[rootID] {
		return nil, fmt.Errorf("%w: item not found or access denied", ErrNotFound) // since just now
	}

	// Something above the root changed, which can change access to all that is in it.
	rootChanged, relistRoot := false, false
	add := func(e FeedEntry) { page.Entries = append(page.Entries, e) }
	for _, c := range changes {
		// Up to since.From the client knows how it was reachable.
		tree := c.item != nil && c.item.TreeGeneration > since.From
		switch {
		case c.item != nil && c.id == rootID:
			root = recordFromEnt(c.item, view.caps[rootID])
			rootChanged, relistRoot = true, relistRoot || tree
		case view.above[c.id]:
			relistRoot = relistRoot || tree
		case c.item != nil && view.reachable[c.id]:
			add(FeedEntry{ItemID: c.id, Item: recordFromEnt(c.item, view.caps[c.id]), Relist: tree && c.item.Kind == driveitem.KindFOLDER})
		case c.item == nil || tree:
			add(FeedEntry{ItemID: c.id})
		}
		// What is left was out of reach already, or went with a folder that is an entry
		// of its own.
	}
	var kept []string
	for _, id := range ended {
		switch {
		case id == rootID || view.above[id]:
			relistRoot = true
		case view.reachable[id]:
			kept = append(kept, id)
		default:
			add(FeedEntry{ItemID: id})
		}
	}
	if len(kept) > 0 {
		records, err := f.GetItems(ctx, p, kept)
		if err != nil {
			return nil, err
		}
		for _, r := range records {
			add(FeedEntry{ItemID: r.ID, Item: r, Relist: r.IsFolder()})
		}
	}
	if rootChanged || relistRoot {
		root.Caps = view.caps[rootID]
		root.ParentID = nil // where the root lies is not theirs to know
		add(FeedEntry{ItemID: rootID, Item: root, Relist: relistRoot && root.IsFolder()})
	}

	// If what was deleted long ago was cleaned up meanwhile, some of it may be missing.
	if d, err = f.db.Drive.Get(ctx, d.ID); err != nil {
		return nil, fmt.Errorf("failed to load drive: %w", err)
	}
	if since.From < d.FeedFloor {
		return nil, ErrTokenExpired
	}
	return page, nil
}

// next selects the rows after the token, from a table with a generation and an id.
func (t feedToken) next(s *sql.Selector) {
	gen, id := s.C(driveitem.FieldGeneration), s.C(driveitem.FieldID)
	if t.After == "" {
		s.Where(sql.GT(gen, t.Generation))
		return
	}
	// The first condition is implied, and lets every database use the index.
	s.Where(sql.And(sql.GTE(gen, t.Generation), sql.Or(sql.GT(gen, t.Generation), sql.GT(id, t.After))))
}

// treeView is how some items relate to a root, for a principal who can list the root.
type treeView struct {
	// reachable has the items at or below the root that the principal gets to by
	// opening one folder after the other.
	reachable map[string]bool
	// above has the folders that the root lies in.
	above map[string]bool
	caps  map[string]authz.Capability
}

// under looks at items from a root. ids has the root itself too.
func (f *FSOps) under(ctx context.Context, p authz.Principal, rootID string, ids []string) (treeView, error) {
	v := treeView{reachable: map[string]bool{}, above: map[string]bool{}}
	chains := map[string][]string{}
	for chunk := range slices.Chunk(ids, chainBatch) {
		if err := f.ancestorChains(ctx, p.TenantID, chunk, chains); err != nil {
			return v, err
		}
	}
	for i, id := range chains[rootID] {
		if i > 0 {
			v.above[id] = true
		}
	}
	var hops []string
	seen := map[string]bool{}
	for _, id := range ids {
		chain := chains[id]
		i := slices.Index(chain, rootID)
		if i < 0 {
			delete(chains, id) // elsewhere in the drive
			continue
		}
		chains[id] = chain[:i+1]
		for _, hop := range chains[id] {
			if !seen[hop] {
				seen[hop] = true
				hops = append(hops, hop)
			}
		}
	}
	var err error
	if v.caps, err = f.authz.CapsMany(ctx, p, hops); err != nil {
		return v, err
	}
	for _, id := range ids {
		if chain := chains[id]; chain != nil {
			v.reachable[id] = !slices.ContainsFunc(chain, func(hop string) bool {
				return v.caps[hop] == 0 || !v.caps[hop].Has(authz.CapList)
			})
		}
	}
	return v, nil
}

// TrimFeed forgets what was deleted for good longer than FeedRetention ago. A client
// that hasn't read the feed since before that lists everything again. It returns how
// many items it forgot, and can be stopped and run again at any point.
func (f *FSOps) TrimFeed(ctx context.Context) (int, error) {
	before := time.Now().UTC().Add(-f.FeedRetention)
	for trimmed := 0; ; {
		rows, err := f.db.DeletedItem.Query().Where(deleteditem.DeletedAtLTE(before)).
			Order(deleteditem.ByDeletedAt(), deleteditem.ByID()).Limit(trimBatch).All(ctx)
		if err != nil {
			return trimmed, fmt.Errorf("failed to list what to forget: %w", err)
		}
		ids, floor := map[string][]string{}, map[string]int64{}
		for _, r := range rows {
			ids[r.DriveID] = append(ids[r.DriveID], r.ID)
			floor[r.DriveID] = max(floor[r.DriveID], r.Generation)
		}
		for driveID := range ids {
			err := f.db.LockDrive(ctx, driveID, func(ctx context.Context, tx *ent.Tx) error {
				err := tx.Drive.Update().Where(drive.ID(driveID), drive.FeedFloorLT(floor[driveID])).
					SetFeedFloor(floor[driveID]).Exec(ctx)
				if err != nil {
					return err
				}
				_, err = tx.DeletedItem.Delete().Where(deleteditem.IDIn(ids[driveID]...)).Exec(ctx)
				return err
			})
			if err != nil {
				return trimmed, fmt.Errorf("drive %s: %w", driveID, err)
			}
			trimmed += len(ids[driveID])
		}
		if len(rows) < trimBatch {
			return trimmed, nil
		}
	}
}
