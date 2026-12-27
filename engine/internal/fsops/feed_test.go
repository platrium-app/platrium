package fsops_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer/transfertest"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/deleteditem"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/driveitem"
)

// mirror is a client that keeps a copy of everything its user can reach. It only
// knows what the API tells it.
type mirror struct {
	e     *env
	p     authz.Principal
	limit int
	roots map[string]*rootCopy
	// between runs before every page of changes but the first.
	between func()
	// expired counts how often it had to list a root again.
	expired int
}

type rootCopy struct {
	token string
	items map[string]*fsops.DriveItemRecord
}

func (e *env) mirror(p authz.Principal, limit int) *mirror {
	return &mirror{e: e, p: p, limit: limit, roots: map[string]*rootCopy{}}
}

// principal is what the next request of the user carries.
func (m *mirror) principal(ctx context.Context) (authz.Principal, error) {
	return m.e.az.Principal(ctx, m.p.TenantID, m.p.UserID)
}

// list adds everything in a folder.
func (m *mirror) list(ctx context.Context, items map[string]*fsops.DriveItemRecord, folderID string) error {
	for after := ""; ; {
		p, err := m.principal(ctx)
		if err != nil {
			return err
		}
		page, err := m.e.fs.GetFolderContents(ctx, p, folderID, fsops.Listing{Limit: 100, After: after})
		if isNotFound(err) || isForbidden(err) {
			return nil // since just now, and the feed will say so
		}
		if err != nil {
			return err
		}
		for _, it := range page {
			items[it.ID] = it
			if it.IsFolder() {
				if err := m.list(ctx, items, it.ID); err != nil {
					return err
				}
			}
		}
		if len(page) < 100 {
			return nil
		}
		after = page[len(page)-1].ID
	}
}

func dropInside(items map[string]*fsops.DriveItemRecord, id string) {
	for _, it := range items {
		if it.ParentID != nil && *it.ParentID == id {
			delete(items, it.ID)
			dropInside(items, it.ID)
		}
	}
}

// sync brings the copy up to date.
func (m *mirror) sync(ctx context.Context) error {
	p, err := m.principal(ctx)
	if err != nil {
		return err
	}
	roots, err := m.e.fs.FeedRoots(ctx, p)
	if err != nil {
		return err
	}
	now := map[string]*rootCopy{}
	for _, r := range roots {
		c := m.roots[r.Item.ID]
		if c != nil && c.token != r.Token {
			err := m.follow(ctx, r.Item.ID, c)
			if isNotFound(err) || isForbidden(err) {
				continue // since just now
			}
			if errors.Is(err, fsops.ErrTokenExpired) {
				m.expired++
				c = nil
			} else if err != nil {
				return err
			}
		}
		if c == nil {
			c = &rootCopy{token: r.Token, items: map[string]*fsops.DriveItemRecord{r.Item.ID: r.Item}}
			r.Item.ParentID = nil
			if err := m.list(ctx, c.items, r.Item.ID); err != nil {
				return err
			}
		}
		now[r.Item.ID] = c
	}
	m.roots = now
	return nil
}

// follow reads the feed of one root to its end, and then applies it.
func (m *mirror) follow(ctx context.Context, rootID string, c *rootCopy) error {
	changes := map[string]fsops.FeedEntry{} // the last one of each item counts
	token := c.token
	for first := true; ; first = false {
		if !first && m.between != nil {
			m.between()
		}
		p, err := m.principal(ctx)
		if err != nil {
			return err
		}
		page, err := m.e.fs.FeedChanges(ctx, p, rootID, token, m.limit)
		if err != nil {
			return err
		}
		for _, e := range page.Entries {
			changes[e.ItemID] = e
		}
		token = page.Next
		if !page.More {
			break
		}
	}
	for id, e := range changes {
		if e.Item != nil {
			c.items[id] = e.Item
		}
	}
	for id, e := range changes {
		if e.Item == nil {
			delete(c.items, id)
			dropInside(c.items, id)
		}
	}
	for id, e := range changes {
		if e.Relist {
			dropInside(c.items, id)
			if err := m.list(ctx, c.items, id); err != nil {
				return err
			}
		}
	}
	dropUnreachable(c.items, rootID)
	c.token = token
	return nil
}

// dropUnreachable removes what no longer leads to the root. It was in a folder that
// went away before the client heard of it. If it comes back, so does a relist.
func dropUnreachable(items map[string]*fsops.DriveItemRecord, rootID string) {
	for again := true; again; {
		again = false
		for id, it := range items {
			if id != rootID && (it.ParentID == nil || items[*it.ParentID] == nil) {
				delete(items, id)
				again = true
			}
		}
	}
}

func describe(it *fsops.DriveItemRecord) string {
	parent, version := "", ""
	if it.ParentID != nil {
		parent = *it.ParentID
	}
	if it.VersionID != nil {
		version = *it.VersionID
	}
	return fmt.Sprintf("%s in %q, version %q, %s", it.Name, parent, version, it.Caps)
}

// check compares the copy with what a client that starts now would get.
func (m *mirror) check(t *testing.T, what string) {
	t.Helper()
	fresh := m.e.mirror(m.p, m.limit)
	if err := fresh.sync(t.Context()); err != nil {
		t.Fatalf("%s: %v", what, err)
	}
	for id := range m.roots {
		if fresh.roots[id] == nil {
			t.Errorf("%s: root %s should be gone", what, id)
		}
	}
	for id, want := range fresh.roots {
		got := m.roots[id]
		if got == nil {
			t.Errorf("%s: root %s is missing", what, id)
			continue
		}
		if got.token != want.token {
			t.Errorf("%s: root %s: the token differs from a new one", what, id)
		}
		for item, w := range want.items {
			if g := got.items[item]; g == nil {
				t.Errorf("%s: %s is missing: %s", what, item, describe(w))
			} else if describe(g) != describe(w) {
				t.Errorf("%s: %s is outdated:\n got %s\nwant %s", what, item, describe(g), describe(w))
			}
		}
		for item, g := range got.items {
			if want.items[item] == nil {
				t.Errorf("%s: %s should be gone: %s", what, item, describe(g))
			}
		}
	}
}

// world changes at random.
type chaos struct {
	e      *env
	rng    *rand.Rand
	actors []authz.Principal // the first one owns the drives
	groups []string
	drives []string
	ran    map[string]*atomic.Int64
}

var chaosOps = []string{
	"folder", "folder", "file", "file", "rename", "version", "move", "move", "trash", "restore",
	"delete", "purge", "grant", "grant", "revoke", "inherit", "join", "leave", "ending", "copy",
}

func newChaos(e *env, seed uint64, actors []authz.Principal, groups, drives []string) *chaos {
	c := &chaos{e: e, rng: rand.New(rand.NewPCG(seed, 1)), actors: actors, groups: groups, drives: drives, ran: map[string]*atomic.Int64{}}
	for _, op := range chaosOps {
		c.ran[op] = &atomic.Int64{}
	}
	return c
}

// with is the same world for another goroutine.
func (c *chaos) with(seed uint64) *chaos {
	other := *c
	other.rng = rand.New(rand.NewPCG(seed, 2))
	return &other
}

func pick[T any](rng *rand.Rand, from []T) T { return from[rng.IntN(len(from))] }

// step does one thing. What isn't allowed, or lost a race, is fine.
func (c *chaos) step(ctx context.Context) error {
	op, owner := pick(c.rng, chaosOps), c.actors[0]
	driveID := pick(c.rng, c.drives)
	item := func(preds ...func(*ent.DriveItemQuery)) string {
		q := c.e.db.DriveItem.Query().Where(driveitem.DriveID(driveID))
		for _, p := range preds {
			p(q)
		}
		ids, err := q.IDs(ctx)
		if err != nil || len(ids) == 0 {
			return driveID
		}
		return pick(c.rng, ids)
	}
	folder := func(q *ent.DriveItemQuery) { q.Where(driveitem.KindEQ(driveitem.KindFOLDER)) }
	file := func(q *ent.DriveItemQuery) { q.Where(driveitem.KindEQ(driveitem.KindFILE)) }
	trashed := func(q *ent.DriveItemQuery) { q.Where(driveitem.TrashedAtNotNil()) }
	name := fmt.Sprintf("%s-%d", op, c.rng.IntN(1000))
	subject := authz.Subject{Type: authz.SubjectUser, ID: pick(c.rng, c.actors[1:]).UserID}
	switch c.rng.IntN(4) {
	case 0:
		subject = authz.Subject{Type: authz.SubjectGroup, ID: pick(c.rng, c.groups)}
	case 1:
		if c.rng.IntN(3) == 0 {
			subject = authz.Subject{Type: authz.SubjectTenant, ID: owner.TenantID}
		}
	}

	var err error
	switch op {
	case "folder":
		_, err = c.e.fs.CreateFolder(ctx, owner, item(folder), name)
	case "file":
		_, err = transfertest.CreateFile(ctx, c.e.tr, transfertest.FileParams{
			Actor: owner, ParentID: item(folder), Name: name, Size: 1, MimeType: "text/plain", HexHashes: []string{hashA}})
	case "version":
		_, err = transfertest.CommitVersion(ctx, c.e.tr, transfertest.VersionParams{
			Actor: owner, FileID: item(file), Size: 1, MimeType: "text/plain", HexHashes: []string{hashB}, Force: true})
	case "copy":
		_, err = c.e.fs.CopyFile(ctx, owner, item(file), "", item(folder), "")
	case "rename":
		_, err = c.e.fs.RenameItem(ctx, owner, item(), name)
	case "move":
		_, err = c.e.fs.MoveItem(ctx, owner, item(), item(folder))
	case "trash":
		_, err = c.e.fs.TrashItem(ctx, owner, item())
	case "restore":
		_, err = c.e.fs.RestoreItem(ctx, owner, item(trashed))
	case "delete":
		err = c.e.deleteForever(owner, item(trashed))
	case "purge":
		_, err = c.e.fs.PurgeTrash(ctx)
	case "grant", "ending":
		role := authz.RoleViewer
		if c.rng.IntN(2) == 0 {
			role = authz.RoleFullEditor
		}
		in := authz.GrantInput{ItemID: item(), Subject: subject, Role: role}
		if op == "ending" {
			at := time.Now().Add(time.Duration(20+c.rng.IntN(100)) * time.Millisecond)
			in.ExpiresAt = &at
		}
		_, err = c.e.az.Grant(ctx, owner, in)
	case "revoke":
		var ids []string
		if ids, err = c.e.db.Grant.Query().IDs(ctx); err == nil && len(ids) > 0 {
			err = c.e.az.Revoke(ctx, owner, pick(c.rng, ids))
		}
	case "inherit":
		err = c.e.az.SetInheritance(ctx, owner, item(), c.rng.IntN(2) == 0)
	case "join":
		err = c.e.az.AddMember(ctx, owner.TenantID, pick(c.rng, c.groups), authz.MemberUser, pick(c.rng, c.actors[1:]).UserID)
	case "leave":
		err = c.e.az.RemoveMember(ctx, owner.TenantID, pick(c.rng, c.groups), authz.MemberUser, pick(c.rng, c.actors[1:]).UserID)
	}
	switch {
	case err == nil:
		c.ran[op].Add(1)
	case isNotFound(err), isForbidden(err), errors.Is(err, fsops.ErrInvalid), errors.Is(err, fsops.ErrConflict),
		errors.Is(err, authz.ErrNotFound), errors.Is(err, authz.ErrForbidden), errors.Is(err, authz.ErrInvalid):
	default:
		return fmt.Errorf("%s: %w", op, err)
	}
	return nil
}

func (e *env) newChaos(t *testing.T, seed uint64) *chaos {
	t.Helper()
	w := e.newWorld(t, "acme")
	actors := []authz.Principal{w.p, e.member(t, w, "bob"), e.member(t, w, "carol")}
	var groups []string
	for _, name := range []string{"red", "blue"} {
		g, err := e.db.Group.Create().SetTenantID(w.tenantID).SetIdpID(w.idp).SetExternalID(name).SetName(name).Save(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		groups = append(groups, g.ID)
	}
	return newChaos(e, seed, actors, groups, []string{w.drive.ID})
}

// TestFeedKeepsCopiesRight does things at random, also between two pages, while three
// people keep copies through the feed.
func TestFeedKeepsCopiesRight(t *testing.T) {
	const seeds, steps = 4, 220
	ran := map[string]int64{}
	expired := 0
	for seed := range uint64(seeds) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			ctx := t.Context()
			e := newEnv(t)
			c := e.newChaos(t, seed)
			step := func() {
				if err := c.step(ctx); err != nil {
					t.Fatal(err)
				}
			}
			var mirrors []*mirror
			for i, p := range c.actors {
				m := e.mirror(p, []int{3, 1, 50}[i])
				pages := 0
				m.between = func() {
					if pages++; pages%4 == 0 {
						step()
					}
				}
				mirrors = append(mirrors, m)
			}
			for i := range steps {
				step()
				if m := pick(c.rng, mirrors); c.rng.IntN(4) == 0 {
					if err := m.sync(ctx); err != nil {
						t.Fatal(err)
					}
				}
				if i%55 == 54 {
					time.Sleep(130 * time.Millisecond) // every share that ends has ended
					for j, m := range mirrors {
						between := m.between
						m.between = nil
						if err := m.sync(ctx); err != nil {
							t.Fatal(err)
						}
						m.check(t, fmt.Sprintf("step %d, person %d", i, j))
						m.between = between
					}
					if t.Failed() {
						t.FailNow()
					}
				}
			}
			for op, n := range c.ran {
				ran[op] += n.Load()
			}
			for _, m := range mirrors {
				expired += m.expired
			}
		})
	}
	for _, op := range chaosOps {
		if ran[op] == 0 {
			t.Errorf("%s never succeeded, so this test says nothing about it", op)
		}
	}
	if expired == 0 {
		t.Error("no token ever expired, so this test says nothing about that")
	}
}

// TestFeedMissesNothing has many writers and readers at the same time.
func TestFeedMissesNothing(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	c := e.newChaos(t, 99)
	const writers, steps = 8, 40
	var writing, reading sync.WaitGroup
	done := make(chan struct{})
	for i := range writers {
		writing.Go(func() {
			c := c.with(uint64(i))
			for range steps {
				if err := c.step(ctx); err != nil {
					t.Error(err)
				}
			}
		})
	}
	var mirrors []*mirror
	var syncs atomic.Int64
	for _, p := range c.actors {
		m := e.mirror(p, 5)
		mirrors = append(mirrors, m)
		reading.Go(func() {
			for {
				if err := m.sync(ctx); err != nil {
					t.Error(err)
					return
				}
				syncs.Add(1)
				select {
				case <-done:
					return
				default:
				}
			}
		})
	}
	writing.Wait()
	time.Sleep(130 * time.Millisecond)
	close(done)
	reading.Wait()
	for i, m := range mirrors {
		if err := m.sync(ctx); err != nil {
			t.Fatal(err)
		}
		m.check(t, fmt.Sprintf("person %d", i))
	}
	t.Logf("%d syncs while writing", syncs.Load())
}

// grant shares an item the way a request does, unlike share, which the feed can't see.
func (e *env) grant(t *testing.T, w world, itemID string, who authz.Principal, role authz.Role) string {
	t.Helper()
	g, err := e.az.Grant(t.Context(), w.p, authz.GrantInput{
		ItemID: itemID, Role: role, Subject: authz.Subject{Type: authz.SubjectUser, ID: who.UserID}})
	if err != nil {
		t.Fatal(err)
	}
	return g.ID
}

func (e *env) token(t *testing.T, p authz.Principal, rootID string) string {
	t.Helper()
	roots, err := e.fs.FeedRoots(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range roots {
		if r.Item.ID == rootID {
			return r.Token
		}
	}
	return ""
}

// changes writes a page as "+name", "*name" to list again, and "-id".
func changes(names map[string]string, page *fsops.FeedPage) string {
	var out []string
	for _, e := range page.Entries {
		switch {
		case e.Item == nil:
			out = append(out, "-"+names[e.ItemID])
		case e.Relist:
			out = append(out, "*"+e.Item.Name)
		default:
			out = append(out, "+"+e.Item.Name)
		}
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// TestWhoSeesWhichChange says for every kind of change what the owner and somebody
// with a share see.
func TestWhoSeesWhichChange(t *testing.T) {
	const gone = "no longer a root"
	must := func(t *testing.T, errs ...error) {
		t.Helper()
		if err := errors.Join(errs...); err != nil {
			t.Fatal(err)
		}
	}
	type scn struct {
		scene
		e       *env
		deep    string // a folder in sub
		share   string // bob's grant on docs
		inTrash string // was in docs
	}
	for _, tc := range []struct {
		name string
		do   func(t *testing.T, s scn)
		// what alice sees of her drive, and bob of docs
		alice, bob string
	}{
		{"create in docs", func(t *testing.T, s scn) { s.e.folder(t, s.w, s.docs, "new") }, "+new", "+new"},
		{"create elsewhere", func(t *testing.T, s scn) { s.e.folder(t, s.w, s.open, "new") }, "+new", ""},
		{"rename a file", func(t *testing.T, s scn) {
			_, err := s.e.fs.RenameItem(t.Context(), s.w.p, s.file, "b.txt")
			must(t, err)
		}, "+b.txt", "+b.txt"},
		{"rename docs", func(t *testing.T, s scn) {
			_, err := s.e.fs.RenameItem(t.Context(), s.w.p, s.docs, "papers")
			must(t, err)
		}, "+papers", "+papers"},
		{"new version", func(t *testing.T, s scn) {
			_, err := transfertest.CommitVersion(t.Context(), s.e.tr, transfertest.VersionParams{
				Actor: s.w.p, FileID: s.file, Size: 1, HexHashes: []string{hashB}, Force: true})
			must(t, err)
		}, "+a.txt", "+a.txt"},
		{"move out of docs", func(t *testing.T, s scn) {
			_, err := s.e.fs.MoveItem(t.Context(), s.w.p, s.sub, s.open)
			must(t, err)
		}, "*sub", "-sub"},
		{"move into docs", func(t *testing.T, s scn) {
			_, err := s.e.fs.MoveItem(t.Context(), s.w.p, s.open, s.docs)
			must(t, err)
		}, "*open", "*open"},
		{"move inside docs", func(t *testing.T, s scn) {
			_, err := s.e.fs.MoveItem(t.Context(), s.w.p, s.file, s.sub)
			must(t, err)
		}, "+a.txt", "+a.txt"},
		{"move docs", func(t *testing.T, s scn) {
			_, err := s.e.fs.MoveItem(t.Context(), s.w.p, s.docs, s.open)
			must(t, err)
		}, "*docs", "*docs"},
		{"trash a folder", func(t *testing.T, s scn) { s.e.trash(t, s.w.p, s.sub) }, "-sub", "-sub"},
		{"trash docs", func(t *testing.T, s scn) { s.e.trash(t, s.w.p, s.docs) }, "-docs", gone},
		{"restore", func(t *testing.T, s scn) {
			_, err := s.e.fs.RestoreItem(t.Context(), s.w.p, s.inTrash)
			must(t, err)
		}, "*in trash", "*in trash"},
		{"trash and purge", func(t *testing.T, s scn) {
			s.e.trash(t, s.w.p, s.sub)
			must(t, s.e.deleteForever(s.w.p, s.sub))
			s.e.purge(t)
		}, "-sub", "-sub"},
		{"move out, then purge there", func(t *testing.T, s scn) {
			_, err := s.e.fs.MoveItem(t.Context(), s.w.p, s.file, s.open)
			must(t, err)
			s.e.trash(t, s.w.p, s.open)
			must(t, s.e.deleteForever(s.w.p, s.open))
			s.e.purge(t)
		}, "-a.txt -open", "-a.txt -open"},
		{"restrict a folder", func(t *testing.T, s scn) {
			must(t, s.e.az.SetInheritance(t.Context(), s.w.p, s.sub, false))
		}, "*sub", "-sub"},
		{"change something hidden", func(t *testing.T, s scn) {
			must(t, s.e.az.SetInheritance(t.Context(), s.w.p, s.sub, false))
			s.e.folder(t, s.w, s.sub, "secret plan")
			_, err := s.e.fs.RenameItem(t.Context(), s.w.p, s.deep, "layoffs")
			must(t, err)
		}, "*sub +layoffs +secret plan", "-sub"},
		{"restrict and open again", func(t *testing.T, s scn) {
			must(t, s.e.az.SetInheritance(t.Context(), s.w.p, s.sub, false),
				s.e.az.SetInheritance(t.Context(), s.w.p, s.sub, true))
		}, "*sub", "*sub"},
		{"more rights", func(t *testing.T, s scn) { s.e.grant(t, s.w, s.docs, s.bob, authz.RoleFullEditor) }, "*docs", "*docs"},
		{"share something inside", func(t *testing.T, s scn) { s.e.grant(t, s.w, s.sub, s.carol, authz.RoleViewer) }, "*sub", "*sub"},
		{"unshare", func(t *testing.T, s scn) { must(t, s.e.az.Revoke(t.Context(), s.w.p, s.share)) }, "*docs", gone},
		{"share above", func(t *testing.T, s scn) {
			_, err := s.e.fs.MoveItem(t.Context(), s.w.p, s.docs, s.open)
			must(t, err)
			s.e.grant(t, s.w, s.open, s.bob, authz.RoleFullEditor)
		}, "*docs *open", "*docs"},
		{"nothing", func(t *testing.T, s scn) {
			must(t, s.e.az.SetInheritance(t.Context(), s.w.p, s.sub, true)) // as it was
		}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			e := newEnv(t)
			s := scn{scene: newScene(t, e), e: e}
			s.deep = e.folder(t, s.w, s.sub, "deep").ID
			s.inTrash = e.folder(t, s.w, s.docs, "in trash").ID
			e.trash(t, s.w.p, s.inTrash)
			s.share = e.grant(t, s.w, s.docs, s.bob, authz.RoleViewer)
			names := map[string]string{s.docs: "docs", s.sub: "sub", s.file: "a.txt", s.open: "open", s.deep: "deep"}
			aliceToken, bobToken := e.token(t, s.w.p, s.w.drive.ID), e.token(t, s.bob, s.docs)
			if e.token(t, s.carol, s.docs) != "" {
				t.Fatal("carol has a root")
			}

			tc.do(t, s)

			page, err := e.fs.FeedChanges(ctx, s.w.p, s.w.drive.ID, aliceToken, 100)
			if err != nil {
				t.Fatal(err)
			}
			if got := changes(names, page); got != tc.alice {
				t.Errorf("alice sees %q, want %q", got, tc.alice)
			}
			page, err = e.fs.FeedChanges(ctx, s.bob, s.docs, bobToken, 100)
			if tc.bob == gone {
				if !isNotFound(err) || e.token(t, s.bob, s.docs) != "" {
					t.Errorf("bob still has docs: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := changes(names, page); got != tc.bob {
				t.Errorf("bob sees %q, want %q", got, tc.bob)
			}
			for _, entry := range page.Entries {
				if entry.ItemID == s.docs && entry.Item.ParentID != nil {
					t.Error("bob learns where docs is")
				}
			}
			if page.Next != e.token(t, s.bob, s.docs) {
				t.Error("the next token differs from the one of the root")
			}
			// carol can't read either.
			if _, err := e.fs.FeedChanges(ctx, s.carol, s.docs, bobToken, 100); !errors.Is(err, fsops.ErrInvalid) {
				t.Errorf("carol with bob's token: %v", err)
			}
		})
	}
}

// A folder is moved, and then renamed, so that a client which is reading in small
// pages finds it later than where it was moved.
func TestMovedWhileReading(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	s := newScene(t, e)
	e.grant(t, s.w, s.docs, s.bob, authz.RoleViewer)
	rename := func(id, name string) {
		t.Helper()
		if _, err := e.fs.RenameItem(ctx, s.w.p, id, name); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		who        authz.Principal
		root, want string
	}{{s.w.p, s.w.drive.ID, "*renamed"}, {s.bob, s.docs, "-sub"}} {
		token := e.token(t, tc.who, tc.root)
		if _, err := e.fs.MoveItem(ctx, s.w.p, s.sub, s.open); err != nil {
			t.Fatal(err)
		}
		rename(s.file, "one")
		rename(s.docs, "two")
		page, err := e.fs.FeedChanges(ctx, tc.who, tc.root, token, 1)
		if err != nil || !page.More {
			t.Fatalf("%+v, %v", page, err)
		}
		rename(s.file, "one again")
		if page, err = e.fs.FeedChanges(ctx, tc.who, tc.root, page.Next, 1); err != nil {
			t.Fatal(err)
		}
		rename(s.sub, "renamed")
		var got []string
		for ; ; page, err = e.fs.FeedChanges(ctx, tc.who, tc.root, page.Next, 1) {
			if err != nil {
				t.Fatal(err)
			}
			got = append(got, changes(map[string]string{s.sub: "sub"}, page))
			if !page.More {
				break
			}
		}
		if got[len(got)-1] != tc.want {
			t.Errorf("pages %q, want the last one to be %q", got, tc.want)
		}
		if _, err := e.fs.MoveItem(ctx, s.w.p, s.sub, s.docs); err != nil {
			t.Fatal(err)
		}
	}
}

// A folder and something in it are new, and before a client hears of the folder, it
// disappears with the one above. The client must not keep what was in it.
func TestLeftOverFromAFolderNeverSeen(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	above := e.folder(t, w, w.drive.ID, "above").ID
	m := e.mirror(w.p, 1)
	if err := m.sync(ctx); err != nil {
		t.Fatal(err)
	}
	between := e.folder(t, w, above, "between").ID
	inner := e.folder(t, w, between, "inner").ID
	if _, err := e.fs.RenameItem(ctx, w.p, between, "comes after inner"); err != nil {
		t.Fatal(err)
	}
	m.between = func() {
		m.between = nil
		e.trash(t, w.p, above)
	}
	if err := m.sync(ctx); err != nil {
		t.Fatal(err)
	}
	m.check(t, "in the trash")
	if _, err := e.fs.RestoreItem(ctx, w.p, above); err != nil {
		t.Fatal(err)
	}
	if err := m.sync(ctx); err != nil {
		t.Fatal(err)
	}
	m.check(t, "restored")
	if m.roots[w.drive.ID].items[inner] == nil {
		t.Error("it didn't come back")
	}
}

// betweenQueries runs disturb once, after as many queries as countdown says.
func betweenQueries(e *env, countdown *int, disturb *func()) {
	e.db.Intercept(ent.InterceptFunc(func(next ent.Querier) ent.Querier {
		return ent.QuerierFunc(func(ctx context.Context, q ent.Query) (ent.Value, error) {
			v, err := next.Query(ctx, q)
			if *countdown--; *countdown == 0 && *disturb != nil {
				do := *disturb
				*disturb = nil
				do()
			}
			return v, err
		})
	}))
}

// Between the query for items and the one for deleted items, a file changes and others
// are deleted for good. The deleted ones are newer, and mustn't hide the file.
func TestDeletedWhileReading(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	s := newScene(t, e)
	m := e.mirror(s.w.p, 2) // so the first page ends with a deleted one
	var countdown int
	var disturb func()
	betweenQueries(e, &countdown, &disturb)
	for after := 1; ; after++ {
		ids := []string{e.folder(t, s.w, s.open, "a").ID, e.folder(t, s.w, s.open, "b").ID}
		if err := m.sync(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := e.fs.RenameItem(ctx, s.w.p, s.prv, fmt.Sprint("private ", after)); err != nil {
			t.Fatal(err)
		}
		countdown, disturb = after, func() {
			if _, err := e.fs.RenameItem(ctx, s.w.p, s.file, fmt.Sprint("file ", after)); err != nil {
				t.Error(err)
			}
			for _, id := range ids {
				e.trash(t, s.w.p, id)
				if err := e.deleteForever(s.w.p, id); err != nil {
					t.Error(err)
				}
			}
			e.purge(t)
		}
		if err := m.sync(ctx); err != nil {
			t.Fatal(err)
		}
		if disturb != nil { // that was all queries
			return
		}
		if err := m.sync(ctx); err != nil {
			t.Fatal(err)
		}
		m.check(t, fmt.Sprint("after query ", after))
		if t.Failed() {
			return
		}
	}
}

// The same for a first copy: the root is renamed after each single query.
func TestRootChangesWhileItIsListed(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	s := newScene(t, e)
	e.grant(t, s.w, s.docs, s.bob, authz.RoleViewer)
	var countdown int
	var disturb func()
	betweenQueries(e, &countdown, &disturb)
	for after := 1; ; after++ {
		countdown, disturb = after, func() {
			if _, err := e.fs.RenameItem(ctx, s.w.p, s.docs, fmt.Sprint("docs ", after)); err != nil {
				t.Error(err)
			}
		}
		m := e.mirror(s.bob, 10)
		if err := m.sync(ctx); err != nil {
			t.Fatal(err)
		}
		if disturb != nil { // that was all queries
			if after < 10 {
				t.Errorf("only %d queries", after)
			}
			return
		}
		if err := m.sync(ctx); err != nil {
			t.Fatal(err)
		}
		m.check(t, fmt.Sprint("after query ", after))
	}
}

// Something changes after each single query that a client's sync makes, one run after
// the other. A folder has moved in or out of bob's reach and is renamed at that moment, so
// its row is suddenly past the generation in which it moved.
func TestChangesBetweenTwoQueries(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	s := newScene(t, e)
	e.folder(t, s.w, s.sub, "in sub")
	e.grant(t, s.w, s.docs, s.bob, authz.RoleViewer)
	bob, alice := e.mirror(s.bob, 2), e.mirror(s.w.p, 2)
	for _, m := range []*mirror{bob, alice} {
		if err := m.sync(ctx); err != nil {
			t.Fatal(err)
		}
	}

	var countdown int
	var disturb func()
	betweenQueries(e, &countdown, &disturb)
	places := []string{s.prv, s.docs}
	runs := 0
	for _, m := range []*mirror{bob, alice} {
		for after := 1; ; after++ {
			for range 2 { // once out of docs, once in
				to := places[runs%2]
				runs++
				if _, err := e.fs.RenameItem(ctx, s.w.p, s.docs, fmt.Sprint("docs ", runs)); err != nil {
					t.Fatal(err)
				}
				if _, err := e.fs.MoveItem(ctx, s.w.p, s.sub, to); err != nil {
					t.Fatal(err)
				}
				countdown, disturb = after, func() {
					if _, err := e.fs.RenameItem(ctx, s.w.p, s.sub, fmt.Sprint("sub ", runs)); err != nil {
						t.Error(err)
					}
				}
				if err := m.sync(ctx); err != nil {
					t.Fatal(err)
				}
				done := disturb != nil
				if done { // the sync has fewer queries than that
					do := disturb
					disturb = nil
					do()
				}
				if err := m.sync(ctx); err != nil {
					t.Fatal(err)
				}
				m.check(t, fmt.Sprintf("after query %d, sub to %s", after, to))
				if t.Failed() {
					return
				}
				if done && to == s.docs {
					goto next
				}
			}
		}
	next:
	}
	if runs < 40 {
		t.Errorf("only %d runs", runs)
	}
}

// One change can cover more items than fit in a page.
func TestManyItemsInOneChange(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	w := e.newWorld(t, "acme")
	want := map[string]bool{}
	var ids []string
	for i := range 7 {
		id := e.folder(t, w, w.drive.ID, fmt.Sprint(i)).ID
		ids = append(ids, id)
		want[id] = true
	}
	token := e.token(t, w.p, w.drive.ID)
	if _, failed, err := e.fs.TrashItems(ctx, w.p, ids); err != nil || len(failed) != 0 {
		t.Fatal(failed, err)
	}
	for more := true; more; {
		page, err := e.fs.FeedChanges(ctx, w.p, w.drive.ID, token, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range page.Entries {
			if c.Item != nil || !want[c.ItemID] {
				t.Errorf("unexpected or twice: %+v", c)
			}
			delete(want, c.ItemID)
		}
		token, more = page.Next, page.More
	}
	if len(want) != 0 {
		t.Errorf("never came: %v", want)
	}
}

// Rights can come and go with a folder that the shared one is in.
func TestChangesAboveASharedFolder(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	s := newScene(t, e)
	inside := e.file(t, s.w, s.sub, "inside", hashA)
	e.grant(t, s.w, s.sub, s.bob, authz.RoleViewer)
	m := e.mirror(s.bob, 10)
	check := func(what string, edit bool) {
		t.Helper()
		c := m.roots[s.sub]
		if c != nil { // only this root, for the other one has the same items
			m.roots = map[string]*rootCopy{s.sub: c}
		}
		if err := m.sync(ctx); err != nil {
			t.Fatal(err)
		}
		m.check(t, what)
		if got := m.roots[s.sub].items[inside].Caps.Has(authz.CapEdit); got != edit {
			t.Errorf("%s: may edit: %v", what, got)
		}
	}
	check("at first", false)
	id := e.grant(t, s.w, s.docs, s.bob, authz.RoleFullEditor)
	check("shared above", true)
	if err := e.az.Revoke(ctx, s.w.p, id); err != nil {
		t.Fatal(err)
	}
	check("unshared above", false)
	ends := time.Now().Add(1500 * time.Millisecond)
	if _, err := e.az.Grant(ctx, s.w.p, authz.GrantInput{ItemID: s.docs, Role: authz.RoleFullEditor, ExpiresAt: &ends,
		Subject: authz.Subject{Type: authz.SubjectUser, ID: s.bob.UserID}}); err != nil {
		t.Fatal(err)
	}
	check("shared above for a while", true)
	time.Sleep(time.Until(ends) + 20*time.Millisecond)
	check("ended above", false)
	if m.expired != 0 {
		t.Error("a token expired")
	}
}

func TestFeedTokens(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	s := newScene(t, e)
	e.fs.FeedEpoch = "one"
	token := e.token(t, s.w.p, s.w.drive.ID)
	read := func(token string) error {
		_, err := e.fs.FeedChanges(ctx, s.w.p, s.w.drive.ID, token, 10)
		return err
	}
	if err := read(token); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "x", "bm90IGpzb24", token[:len(token)-4]} {
		wantErr(t, "token "+bad, read(bad), fsops.ErrInvalid)
	}
	_, err := e.fs.FeedChanges(ctx, s.w.p, s.docs, token, 10)
	wantErr(t, "the token of another root", err, fsops.ErrInvalid)
	_, err = e.fs.FeedChanges(ctx, authz.Principal{}, s.docs, token, 10)
	if err == nil {
		t.Error("nobody can read")
	}

	e.fs.FeedEpoch = "two"
	wantErr(t, "another epoch", read(token), fsops.ErrTokenExpired)
	e.fs.FeedEpoch = "one"

	// A database from before the token was made.
	if err := e.db.Drive.UpdateOneID(s.w.drive.ID).AddGeneration(-1).Exec(db.Unguarded(ctx)); err != nil {
		t.Fatal(err)
	}
	wantErr(t, "a token from the future", read(token), fsops.ErrTokenExpired)
	if err := e.db.Drive.UpdateOneID(s.w.drive.ID).AddGeneration(1).Exec(db.Unguarded(ctx)); err != nil {
		t.Fatal(err)
	}

	if err := e.db.Tenant.UpdateOneID(s.w.tenantID).SetAllowPublicSharing(false).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	other := read(token)
	if err := e.db.Tenant.UpdateOneID(s.w.tenantID).SetAllowPublicSharing(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(other, read(token)); !errors.Is(err, fsops.ErrTokenExpired) {
		t.Errorf("the public setting changed: %v", err)
	}
}

func TestFeedAfterGroupChanges(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	s := newScene(t, e)
	team, err := e.db.Group.Create().SetTenantID(s.w.tenantID).SetIdpID(s.w.idp).SetExternalID("team").SetName("team").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.az.Grant(ctx, s.w.p, authz.GrantInput{ItemID: s.sub, Role: authz.RoleViewer,
		Subject: authz.Subject{Type: authz.SubjectGroup, ID: team.ID}}); err != nil {
		t.Fatal(err)
	}
	if err := e.az.SetInheritance(ctx, s.w.p, s.sub, false); err != nil {
		t.Fatal(err)
	}
	e.grant(t, s.w, s.docs, s.bob, authz.RoleViewer)
	m := e.mirror(s.bob, 10)
	sync := func(what string, sub bool) {
		t.Helper()
		if err := m.sync(ctx); err != nil {
			t.Fatal(err)
		}
		m.check(t, what)
		if got := m.roots[s.docs].items[s.sub] != nil; got != sub {
			t.Errorf("%s: sub is there: %v", what, got)
		}
	}
	sync("before", false)
	carol := e.token(t, s.carol, s.docs)
	alice := e.token(t, s.w.p, s.w.drive.ID)
	if err := e.az.AddMember(ctx, s.w.tenantID, team.ID, authz.MemberUser, s.bob.UserID); err != nil {
		t.Fatal(err)
	}
	sync("joined", true)
	if err := e.az.RemoveMember(ctx, s.w.tenantID, team.ID, authz.MemberUser, s.bob.UserID); err != nil {
		t.Fatal(err)
	}
	sync("left", false)
	if m.expired != 2 {
		t.Errorf("listed again %d times, want 2", m.expired)
	}
	// It is nothing to anybody else.
	if e.token(t, s.carol, s.docs) != carol || e.token(t, s.w.p, s.w.drive.ID) != alice {
		t.Error("others have to list again too")
	}
}

func TestSharesThatEnd(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	s := newScene(t, e)
	e.grant(t, s.w, s.docs, s.bob, authz.RoleViewer)
	if err := e.az.SetInheritance(ctx, s.w.p, s.sub, false); err != nil {
		t.Fatal(err)
	}
	ends := time.Now().Add(1500 * time.Millisecond)
	for id, role := range map[string]authz.Role{s.sub: authz.RoleViewer, s.file: authz.RoleFullEditor} {
		if _, err := e.az.Grant(ctx, s.w.p, authz.GrantInput{ItemID: id, Role: role, ExpiresAt: &ends,
			Subject: authz.Subject{Type: authz.SubjectUser, ID: s.bob.UserID}}); err != nil {
			t.Fatal(err)
		}
	}
	m := e.mirror(s.bob, 10)
	if err := m.sync(ctx); err != nil {
		t.Fatal(err)
	}
	before := m.roots[s.docs].token
	if items := m.roots[s.docs].items; items[s.sub] == nil || !items[s.file].Caps.Has(authz.CapEdit) {
		t.Fatal("the shares don't work")
	}
	time.Sleep(time.Until(ends) + 20*time.Millisecond)

	page, err := e.fs.FeedChanges(ctx, s.bob, s.docs, before, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := changes(map[string]string{s.sub: "sub"}, page); got != "+a.txt -sub" {
		t.Errorf("after they ended: %q", got)
	}
	if err := m.sync(ctx); err != nil {
		t.Fatal(err)
	}
	m.check(t, "after")
	if page, err = e.fs.FeedChanges(ctx, s.bob, s.docs, page.Next, 10); err != nil || len(page.Entries) != 0 {
		t.Errorf("it came twice: %+v, %v", page, err)
	}
}

func TestTrimFeed(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	s := newScene(t, e)
	before := e.token(t, s.w.p, s.w.drive.ID)
	e.trash(t, s.w.p, s.sub)
	if err := e.deleteForever(s.w.p, s.sub); err != nil {
		t.Fatal(err)
	}
	e.purge(t)
	after := e.token(t, s.w.p, s.w.drive.ID)

	trim := func(want int) {
		t.Helper()
		if n, err := e.fs.TrimFeed(ctx); err != nil || n != want {
			t.Fatalf("trimmed %d, %v, want %d", n, err, want)
		}
	}
	trim(0) // it is new
	if _, err := e.fs.FeedChanges(ctx, s.w.p, s.w.drive.ID, before, 10); err != nil {
		t.Fatal(err)
	}
	row := e.db.DeletedItem.Query().Where(deleteditem.ID(s.sub)).OnlyX(ctx)
	e.fs.FeedRetention = 0
	trim(1)
	trim(0)
	if d := e.db.Drive.Query().Where(drive.ID(s.w.drive.ID)).OnlyX(ctx); d.FeedFloor != row.Generation {
		t.Errorf("floor %d, want %d", d.FeedFloor, row.Generation)
	}
	_, err := e.fs.FeedChanges(ctx, s.w.p, s.w.drive.ID, before, 10)
	wantErr(t, "a token from before", err, fsops.ErrTokenExpired)
	if e.token(t, s.w.p, s.w.drive.ID) != after {
		t.Error("cleaning up looks like a change")
	}
	if _, err := e.fs.FeedChanges(ctx, s.w.p, s.w.drive.ID, after, 10); err != nil {
		t.Errorf("a token from after: %v", err)
	}
}

// Naming or deleting an old version is a change of the file, but doesn't make it newer.
func TestVersionHistoryInTheFeed(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t)
	s := newScene(t, e)
	item := e.db.DriveItem.GetX(ctx, s.file)
	first := *item.CurrentVersionID
	if _, err := transfertest.CommitVersion(ctx, e.tr, transfertest.VersionParams{
		Actor: s.w.p, FileID: s.file, Size: 1, HexHashes: []string{hashB}, Force: true}); err != nil {
		t.Fatal(err)
	}
	item = e.db.DriveItem.GetX(ctx, s.file)
	for what, do := range map[string]func() error{
		"name": func() error { _, err := e.fs.RenameFileVersion(ctx, s.w.p, s.file, first, "draft"); return err },
	} {
		token := e.token(t, s.w.p, s.w.drive.ID)
		if err := do(); err != nil {
			t.Fatal(err)
		}
		page, err := e.fs.FeedChanges(ctx, s.w.p, s.w.drive.ID, token, 10)
		if err != nil || changes(nil, page) != "+a.txt" {
			t.Errorf("%s: %+v, %v", what, page, err)
		}
	}
	token := e.token(t, s.w.p, s.w.drive.ID)
	if err := e.fs.DeleteFileVersion(ctx, s.w.p, s.file, first); err != nil {
		t.Fatal(err)
	}
	if page, err := e.fs.FeedChanges(ctx, s.w.p, s.w.drive.ID, token, 10); err != nil || changes(nil, page) != "+a.txt" {
		t.Errorf("delete: %+v, %v", page, err)
	}
	if now := e.db.DriveItem.GetX(ctx, s.file); !now.UpdatedAt.Equal(item.UpdatedAt) {
		t.Error("the file looks newer than its content")
	}
}
