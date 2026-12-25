// Package search finds files and folders. It decides where a user may look, what comes
// first and what they may see. Finding candidates is a separate part (see names.go).
package search

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"platrium/internal/apperr"
	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/searchname"
)

const (
	// timeLimit is how long one search may take.
	timeLimit = 5 * time.Second
	// wordLen is how long the longest word must be to look for it inside every name.
	wordLen = 3
	// maxWords is how many words are looked for. More only change the order.
	maxWords = 16
	// maxBatch is how many candidates are looked at in one go.
	maxBatch = 500
)

// Search finds files and folders by name.
type Search struct {
	db    *db.DB
	fs    *fsops.FSOps
	authz authz.Authorizer
}

// New returns a Search.
func New(d *db.DB, fs *fsops.FSOps, az authz.Authorizer) *Search {
	return &Search{db: d, fs: fs, authz: az}
}

// Query is what somebody looks for.
type Query struct {
	// Text has the words that a name must have, in any order. Without any, the filter
	// alone decides.
	Text string
	// Typing is true while the user still types. See Narrowing.
	Typing bool
	// FolderID is the folder the user looks at, or empty. What is in it comes first,
	// then what is in its drive.
	FolderID string
	Filter   Filter
	Limit    int
	// After is the Cursor of the last hit of the previous page.
	After string
}

// Filter leaves out what doesn't match all of it. The zero value matches everything.
type Filter struct {
	Types []Type
	// ModifiedFrom is included, ModifiedBefore isn't.
	ModifiedFrom, ModifiedBefore time.Time
	Place                        Place
	// DriveID is the only drive to look in.
	DriveID string
	// OwnerID is the user who owns the drive. A shared drive has no owner.
	OwnerID string
}

// Place is a part of what a user can reach.
type Place string

const (
	Everywhere   Place = "EVERYWHERE"
	MyDrive      Place = "MY_DRIVE"
	SharedWithMe Place = "SHARED_WITH_ME"
)

// Narrowing says what a search did less of, because its words have only one or two
// letters. No index finds those inside names.
type Narrowing string

const (
	NotNarrowed Narrowing = ""
	// NameStart is while typing: only names that start with the text.
	NameStart Narrowing = "NAME_START"
	// CurrentDrive is after that: only the drive of the current folder, or the user's own.
	CurrentDrive Narrowing = "CURRENT_DRIVE"
)

// Match is where the words were found.
type Match string

// InName means that the name has them.
const InName Match = "NAME"

// Hit is a file or folder that was found.
type Hit struct {
	Item *fsops.DriveItemRecord
	// Location is the folders it is in, the drive first. It starts at the topmost one
	// that the user can open.
	Location []*fsops.Folder
	Matched  []Match
	Cursor   string
}

// Result is a page of hits.
type Result struct {
	Hits     []Hit
	HasMore  bool
	Narrowed Narrowing
}

// Search returns the hits that p can see, the best first:
//
//  1. names that are exactly the text, with or without an extension, wherever they are
//  2. what is in the current folder and its subfolders
//  3. the rest of its drive
//  4. everything else
//
// Within each, names that start with the text come first, then those where every word
// starts a word, then the rest, and the latest first among equals.
func (s *Search) Search(ctx context.Context, p authz.Principal, q Query) (*Result, error) {
	if err := fsops.RequireActor(p); err != nil {
		return nil, err
	}
	limited, cancel := context.WithTimeout(ctx, timeLimit)
	defer cancel()
	res, err := s.search(limited, p, q)
	if err != nil && ctx.Err() == nil && errors.Is(limited.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("%w: the search took too long, try a longer word or a filter", apperr.ErrInvalid)
	}
	return res, err
}

func (s *Search) search(ctx context.Context, p authz.Principal, q Query) (*Result, error) {
	res := &Result{}
	pos, err := parseCursor(q.After)
	if err != nil {
		return nil, err
	}
	m := match{filter: q.Filter}
	m.text, m.words = simplify(q.Text)
	if m.text == "" && len(q.Filter.Types) == 0 && q.Filter.ModifiedFrom.IsZero() && q.Filter.ModifiedBefore.IsZero() &&
		q.Filter.OwnerID == "" && q.Filter.DriveID == "" && (q.Filter.Place == "" || q.Filter.Place == Everywhere) {
		return res, nil
	}
	all, own, err := s.reach(ctx, p, q.Filter)
	if err != nil {
		return nil, err
	}
	folder, err := s.currentFolder(ctx, p, q.FolderID)
	if err != nil {
		return nil, err
	}

	// The words are sorted, the longest first.
	if len(m.words) > 0 && utf8.RuneCountInString(m.words[0]) < wordLen {
		if q.Typing {
			m.start, res.Narrowed = true, NameStart
		} else if (q.Filter.Place == "" || q.Filter.Place == Everywhere) && q.Filter.DriveID == "" {
			res.Narrowed = CurrentDrive
			if folder.driveID != "" {
				own = folder.driveID
			}
			all, _ = all.split(own)
		}
	}
	if all.roots, all.wide, err = s.measure(ctx, all.roots); err != nil {
		return nil, err
	}
	r := &run{Search: s, p: p, match: m, folder: folder}
	r.scopes[exact] = all
	r.scopes[inDrive], r.scopes[elsewhere] = all.split(folder.driveID)
	r.scopes[inFolder] = r.scopes[inDrive]

	batch := q.Limit + 1 // one more says whether there is another page
	for pos.Section < sections && !res.HasMore {
		found, err := r.next(ctx, pos, batch)
		if err != nil {
			return nil, err
		}
		if pos.Section == inDrive {
			// These came with the folder.
			if err := r.loadFolder(ctx); err != nil {
				return nil, err
			}
		}
		ids := make([]string, 0, len(found))
		for _, c := range found {
			if pos.Section != inDrive || !r.isInFolder[c.ID] {
				ids = append(ids, c.ID)
			}
		}
		items, err := s.fs.GetItems(ctx, p, ids)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]*fsops.DriveItemRecord, len(items))
		for _, it := range items {
			byID[it.ID] = it
		}
		for _, c := range found {
			pos.After = &c.key
			it := byID[c.ID]
			if it == nil || !it.Caps.Has(authz.CapView) {
				continue
			}
			if len(res.Hits) == q.Limit {
				res.HasMore = true
				break
			}
			hit := Hit{Item: it, Cursor: pos.String()}
			if m.text != "" {
				hit.Matched = []Match{InName}
			}
			res.Hits = append(res.Hits, hit)
		}
		if len(found) < batch {
			pos = position{Section: pos.Section + 1}
		}
		batch = min(max(2*batch, 100), maxBatch)
	}

	ids := make([]string, len(res.Hits))
	for i, h := range res.Hits {
		ids[i] = h.Item.ID
	}
	paths, err := s.fs.ItemPaths(ctx, p, ids)
	if err != nil {
		return nil, err
	}
	for i := range res.Hits {
		res.Hits[i].Location = paths[res.Hits[i].Item.ID]
	}
	return res, nil
}

// simplify turns what was typed into what search_name has, and splits it into words, the
// longest first.
func simplify(text string) (string, []string) {
	text = searchname.Of(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(text, "")))
	words := strings.Fields(text)
	slices.SortFunc(words, func(a, b string) int {
		if c := utf8.RuneCountInString(b) - utf8.RuneCountInString(a); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	words = slices.Compact(words)
	return text, words[:min(len(words), maxWords)]
}

// scope is where to look: whole drives, and items with everything in them.
type scope struct {
	drives []string
	roots  []authz.SharedRoot
	// wide is roots with so much in them that it isn't listed. See names.
	wide []authz.SharedRoot
}

// split takes one drive out of a scope.
func (s scope) split(driveID string) (in, out scope) {
	for _, d := range s.drives {
		if d == driveID {
			in.drives = append(in.drives, d)
		} else {
			out.drives = append(out.drives, d)
		}
	}
	here := func(r authz.SharedRoot) bool { return r.DriveID == driveID }
	in.roots, out.roots = partition(s.roots, here)
	in.wide, out.wide = partition(s.wide, here)
	return in, out
}

func partition(roots []authz.SharedRoot, in func(authz.SharedRoot) bool) (yes, no []authz.SharedRoot) {
	for _, r := range roots {
		if in(r) {
			yes = append(yes, r)
		} else {
			no = append(no, r)
		}
	}
	return yes, no
}

// reach returns where p may look, as far as the filter allows, and their own drive. It is
// what they own and what was shared with them or their groups. Something open to the whole
// organization or by link isn't part of it, else searching would show things to people who
// were never told about them.
func (s *Search) reach(ctx context.Context, p authz.Principal, f Filter) (all scope, own string, err error) {
	owned, err := s.db.Drive.Query().Where(drive.TenantID(p.TenantID), drive.OwnerID(p.UserID)).
		Order(drive.ByCreatedAt(), drive.ByID()).IDs(ctx)
	if err != nil {
		return all, "", fmt.Errorf("failed to load drives: %w", err)
	}
	if len(owned) > 0 {
		own = owned[0]
	}
	if f.Place != SharedWithMe {
		all.drives = owned
	}
	if f.Place != MyDrive {
		shared, err := s.authz.SharedRoots(ctx, p)
		if err != nil {
			return all, "", err
		}
		whole := map[string]bool{}
		if f.Place != SharedWithMe {
			for _, r := range shared {
				if r.ItemID == r.DriveID {
					whole[r.DriveID] = true
					all.drives = append(all.drives, r.DriveID)
				}
			}
		}
		for _, r := range shared {
			if r.ItemID != r.DriveID && !whole[r.DriveID] {
				all.roots = append(all.roots, r)
			}
		}
	}
	if f.DriveID != "" {
		all, _ = all.split(f.DriveID)
	}
	if f.OwnerID != "" {
		theirs, err := s.db.Drive.Query().Where(drive.TenantID(p.TenantID), drive.OwnerID(f.OwnerID)).IDs(ctx)
		if err != nil {
			return all, "", fmt.Errorf("failed to load drives: %w", err)
		}
		var kept scope
		for _, id := range theirs {
			in, _ := all.split(id)
			kept.drives = append(kept.drives, in.drives...)
			kept.roots = append(kept.roots, in.roots...)
		}
		all = kept
	}
	return all, own, nil
}

type currentFolder struct{ id, driveID string }

// currentFolder is empty for a folder that p can't open, which may just have been deleted.
func (s *Search) currentFolder(ctx context.Context, p authz.Principal, id string) (currentFolder, error) {
	if id == "" {
		return currentFolder{}, nil
	}
	ok, err := s.authz.Check(ctx, p, id, authz.CapList)
	if err != nil || !ok {
		return currentFolder{}, err
	}
	drives, err := s.db.DriveItem.Query().Where(driveitem.ID(id), driveitem.TenantID(p.TenantID)).
		Select(driveitem.FieldDriveID).Strings(ctx)
	if err != nil || len(drives) == 0 {
		return currentFolder{}, err
	}
	return currentFolder{id: id, driveID: drives[0]}, nil
}

// section is a group of hits, in the order they are listed.
type section int

const (
	exact section = iota
	inFolder
	inDrive
	elsewhere
	sections
)

// run is one search while it goes through the sections.
type run struct {
	*Search
	p      authz.Principal
	match  match
	folder currentFolder
	scopes [sections]scope

	// folderHits is what is in the current folder, once loaded.
	folderHits []candidate
	isInFolder map[string]bool
}

// next returns up to limit candidates of a section. Fewer mean that it has no more.
func (r *run) next(ctx context.Context, pos position, limit int) ([]candidate, error) {
	switch pos.Section {
	case exact:
		if r.match.text == "" {
			return nil, nil
		}
	case inFolder:
		if err := r.loadFolder(ctx); err != nil {
			return nil, err
		}
		rest := r.folderHits
		if pos.After != nil {
			i, _ := slices.BinarySearchFunc(rest, *pos.After, func(c candidate, k key) int {
				if c.compare(k) <= 0 {
					return -1
				}
				return 1
			})
			rest = rest[i:]
		}
		return rest[:min(limit, len(rest))], nil
	}
	return r.names(ctx, ask{match: r.match, tenantID: r.p.TenantID, exact: pos.Section == exact, scope: r.scopes[pos.Section], after: pos.After, limit: limit})
}

// loadFolder finds what is in the current folder. Only the ancestors of an item say that
// it is in a subfolder, so it takes the best matches of the drive and looks. The folder's
// own children are asked for too, so that none of them is missed. What is deeper and not
// among the best comes with the rest of the drive.
func (r *run) loadFolder(ctx context.Context) error {
	if r.isInFolder != nil {
		return nil
	}
	r.isInFolder = map[string]bool{}
	if r.folder.id == r.folder.driveID { // none, or it is the drive
		return nil
	}
	in := ask{match: r.match, tenantID: r.p.TenantID, scope: r.scopes[inFolder], limit: maxBatch}
	best, err := r.names(ctx, in)
	if err != nil {
		return err
	}
	in.parentID = r.folder.id
	children, err := r.names(ctx, in)
	if err != nil {
		return err
	}
	for _, c := range children {
		r.isInFolder[c.ID] = true
	}
	r.folderHits = children
	best = slices.DeleteFunc(best, func(c candidate) bool { return r.isInFolder[c.ID] })
	ids := make([]string, len(best))
	for i, c := range best {
		ids[i] = c.ID
	}
	chains, err := r.fs.AncestorIDs(ctx, r.p.TenantID, ids)
	if err != nil {
		return err
	}
	for _, c := range best {
		if chain := chains[c.ID]; len(chain) > 1 && slices.Contains(chain[1:], r.folder.id) {
			r.isInFolder[c.ID] = true
			r.folderHits = append(r.folderHits, c)
		}
	}
	slices.SortFunc(r.folderHits, func(a, b candidate) int { return a.compare(b.key) })
	return nil
}

// position is where a list goes on.
type position struct {
	Section section `json:"s"`
	After   *key    `json:"k,omitempty"`
}

func (p position) String() string {
	b, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(b)
}

func parseCursor(cursor string) (position, error) {
	var p position
	if cursor == "" {
		return p, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	if err != nil || p.Section < 0 {
		return p, fmt.Errorf("%w: bad cursor", apperr.ErrInvalid)
	}
	return p, nil
}
