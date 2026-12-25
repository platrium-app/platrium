package search

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"platrium/internal/authz"
	"platrium/internal/infra/db"
)

// match is what an item must be like.
type match struct {
	// text is what was typed, and words its words, the longest first. Both are
	// simplified like search_name.
	text  string
	words []string
	// start is true if only names that start with the text count.
	start  bool
	filter Filter
}

// ask is a question for candidates.
type ask struct {
	match
	tenantID string
	scope    scope
	// exact asks for names that are the text, else for all the others.
	exact bool
	// parentID leaves only the children of a folder, if set.
	parentID string
	after    *key
	limit    int
}

// key is a candidate's place in its section.
type key struct {
	// Rank is 0 for the best.
	Rank int       `json:"r"`
	At   time.Time `json:"t"`
	ID   string    `json:"i"`
}

func (k key) compare(o key) int {
	return cmp.Or(cmp.Compare(k.Rank, o.Rank), o.At.Compare(k.At), strings.Compare(k.ID, o.ID))
}

// candidate is an item that matches. Whether the user may see it is not checked yet.
type candidate struct{ key }

const (
	// chunk is how many drives or items one statement is asked about.
	chunk = 1000
	// maxDepth bounds the walk down from a shared folder.
	maxDepth = 1024
)

// maxWalk is how many items a search lists to look only in what was shared. Tests change
// it.
var maxWalk = 5000

// names finds candidates by name, in order. It looks in the index of a drive's names, or,
// for shared items, at everything in them. For wide ones that would take too long. So
// it looks in their whole drives, and leaves out what isn't in one of them. They have a
// good part of the matches, or there are few.
func (s *Search) names(ctx context.Context, a ask) ([]candidate, error) {
	var out []candidate
	find := func(within scope) error {
		found, err := s.namesIn(ctx, a, within)
		out = append(out, found...)
		return err
	}
	for ids := range slices.Chunk(a.scope.drives, chunk) {
		if err := find(scope{drives: ids}); err != nil {
			return nil, err
		}
	}
	for roots := range slices.Chunk(a.scope.roots, chunk) {
		if err := find(scope{roots: roots}); err != nil {
			return nil, err
		}
	}
	if len(a.scope.wide) > 0 {
		found, err := s.namesInWide(ctx, a)
		if err != nil {
			return nil, err
		}
		out = append(out, found...)
	}
	slices.SortFunc(out, func(a, b candidate) int { return a.compare(b.key) })
	out = slices.Compact(out) // a folder and one inside it can both be shared
	return out[:min(len(out), a.limit)], nil
}

func (s *Search) namesInWide(ctx context.Context, a ask) ([]candidate, error) {
	isRoot := map[string]bool{}
	var drives []string
	for _, r := range a.scope.wide {
		isRoot[r.ItemID] = true
		drives = append(drives, r.DriveID)
	}
	in := a
	in.scope = scope{drives: slices.Compact(slices.Sorted(slices.Values(drives)))}
	in.limit = max(a.limit, 100)
	var out []candidate
	for len(out) < a.limit {
		found, err := s.names(ctx, in)
		if err != nil {
			return nil, err
		}
		ids := make([]string, len(found))
		for i, c := range found {
			ids[i] = c.ID
		}
		chains, err := s.fs.AncestorIDs(ctx, a.tenantID, ids)
		if err != nil {
			return nil, err
		}
		for _, c := range found {
			if slices.ContainsFunc(chains[c.ID], func(id string) bool { return isRoot[id] }) {
				out = append(out, c)
			}
		}
		if len(found) < in.limit {
			break
		}
		in.after = &found[len(found)-1].key
		in.limit = maxBatch
	}
	return out[:min(len(out), a.limit)], nil
}

// measure says which roots are wide: those in the drives where the most was shared, until
// what is left is quick to list.
func (s *Search) measure(ctx context.Context, roots []authz.SharedRoot) (small, wide []authz.SharedRoot, err error) {
	total, err := s.countIn(ctx, roots)
	if err != nil || total <= maxWalk {
		return roots, nil, err
	}
	slices.SortStableFunc(roots, func(a, b authz.SharedRoot) int { return strings.Compare(a.DriveID, b.DriveID) })
	type group struct {
		roots []authz.SharedRoot
		items int
	}
	var groups []group
	for len(roots) > 0 {
		n := 1
		for n < len(roots) && roots[n].DriveID == roots[0].DriveID {
			n++
		}
		items, err := s.countIn(ctx, roots[:n])
		if err != nil {
			return nil, nil, err
		}
		groups = append(groups, group{roots[:n], items})
		roots = roots[n:]
	}
	slices.SortStableFunc(groups, func(a, b group) int { return cmp.Compare(a.items, b.items) })
	total = 0
	for _, g := range groups {
		if total += g.items; total <= maxWalk {
			small = append(small, g.roots...)
		} else {
			wide = append(wide, g.roots...)
		}
	}
	return small, wide, nil
}

// countIn counts what is in some items, but stops after maxWalk.
func (s *Search) countIn(ctx context.Context, roots []authz.SharedRoot) (int, error) {
	total := 0
	for part := range slices.Chunk(roots, chunk) {
		var q statement
		q.tree(part)
		q.add(fmt.Sprintf("SELECT COUNT(*) FROM (SELECT id FROM tree LIMIT %d) found", maxWalk+1))
		var n int
		rows, err := s.db.QueryContext(ctx, s.db.Rebind(q.sql.String()), q.args...)
		if err != nil {
			return 0, fmt.Errorf("failed to count shared items: %w", err)
		}
		for rows.Next() {
			err = rows.Scan(&n)
		}
		rows.Close()
		if err = cmp.Or(err, rows.Err()); err != nil {
			return 0, fmt.Errorf("failed to count shared items: %w", err)
		}
		if total += n; total > maxWalk {
			break
		}
	}
	return total, nil
}

// namesIn is names for either some drives or some items. Without filters it only needs
// the columns of the index on (drive_id, search_name, updated_at, id).
func (s *Search) namesIn(ctx context.Context, a ask, within scope) ([]candidate, error) {
	var q statement
	if len(within.roots) > 0 {
		q.tree(within.roots)
	}
	q.add("SELECT id, updated_at, name_rank FROM (SELECT i.id, i.updated_at, ").rank(a.match, a.exact)
	q.add(" AS name_rank FROM drive_items i WHERE ")
	if len(within.roots) > 0 {
		q.add("i.id IN (SELECT id FROM tree)")
	} else {
		q.in("i.drive_id", within.drives)
		q.add(" AND i.id <> i.drive_id") // the drive itself
	}
	if a.parentID != "" {
		q.add(" AND i.parent_id = ?", a.parentID)
	}
	q.names(s.db, a)
	q.filter(a.filter)
	q.add(") found")
	if k := a.after; k != nil {
		q.add(" WHERE (name_rank > ? OR name_rank = ? AND (updated_at < ? OR updated_at = ? AND id > ?))", k.Rank, k.Rank, k.At, k.At, k.ID)
	}
	q.add(fmt.Sprintf(" ORDER BY name_rank, updated_at DESC, id LIMIT %d", a.limit))

	rows, err := s.db.QueryContext(ctx, s.db.Rebind(q.sql.String()), q.args...)
	if err != nil {
		return nil, fmt.Errorf("failed to search names: %w", err)
	}
	defer rows.Close()
	var out []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.ID, &c.At, &c.Rank); err != nil {
			return nil, fmt.Errorf("failed to scan a candidate: %w", err)
		}
		c.At = c.At.UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

// statement is SQL that is put together, with its arguments.
type statement struct {
	sql  strings.Builder
	args []any
}

func (q *statement) add(sql string, args ...any) *statement {
	q.sql.WriteString(sql)
	q.args = append(q.args, args...)
	return q
}

func (q *statement) in(column string, ids []string) {
	q.add(column + " IN (?" + strings.Repeat(", ?", len(ids)-1) + ")")
	for _, id := range ids {
		q.args = append(q.args, id)
	}
}

// tree starts a statement with a table of the IDs of some items and all that is in them.
func (q *statement) tree(roots []authz.SharedRoot) {
	ids := make([]string, len(roots))
	for i, r := range roots {
		ids[i] = r.ItemID
	}
	q.add("WITH RECURSIVE tree(id, tenant_id, depth) AS (SELECT id, tenant_id, 0 FROM drive_items WHERE trashed_at IS NULL AND ").in("id", ids)
	q.add(" UNION ALL SELECT c.id, c.tenant_id, t.depth + 1 FROM drive_items c JOIN tree t ON c.parent_id = t.id AND c.tenant_id = t.tenant_id WHERE c.trashed_at IS NULL AND t.depth < ?) ", maxDepth)
}

// like adds a condition that is true if one of the patterns fits.
func (q *statement) like(column string, patterns ...string) {
	q.add("(")
	for i, p := range patterns {
		if i > 0 {
			q.add(" OR ")
		}
		q.add(column+" LIKE ?"+db.LikeEscape, p)
	}
	q.add(")")
}

// beforeWord is what a word in a name comes after.
var beforeWord = []string{" ", "-", "_", ".", "(", "[", "+", ","}

// rank adds the number that names are sorted by.
func (q *statement) rank(m match, exact bool) {
	if m.text == "" || exact || m.start {
		q.add("0")
		return
	}
	q.add("CASE WHEN ").like("i.search_name", db.EscapeLike(m.text)+"%")
	q.add(" THEN 0 WHEN ")
	for i, w := range m.words {
		if i > 0 {
			q.add(" AND ")
		}
		w = db.EscapeLike(w) + "%"
		patterns := []string{w}
		for _, b := range beforeWord {
			patterns = append(patterns, "%"+db.EscapeLike(b)+w)
		}
		q.like("i.search_name", patterns...)
	}
	q.add(" THEN 1 ELSE 2 END")
}

// names adds the conditions for the name.
func (q *statement) names(d *db.DB, a ask) {
	if a.text == "" {
		return
	}
	text := db.EscapeLike(a.text)
	// The range is for the index. "/" is the character after ".", and in no name.
	switch {
	case a.exact:
		q.add(" AND i.search_name >= ? AND i.search_name < ? AND ", a.text, a.text+"/")
	case a.start:
		q.add(" AND i.search_name >= ? AND i.search_name < ? AND NOT ", a.text, a.text+"\U0010ffff")
	default:
		for _, w := range a.words {
			cond, args := d.NameContains(w)
			q.add(" AND "+cond, args...)
		}
		q.add(" AND NOT ")
	}
	q.add("(i.search_name = ? OR i.search_name LIKE ?"+db.LikeEscape+" AND i.search_name NOT LIKE ?"+db.LikeEscape+")",
		a.text, text+".%", text+".%.%")
}

func (q *statement) filter(f Filter) {
	if !f.ModifiedFrom.IsZero() {
		q.add(" AND i.updated_at >= ?", f.ModifiedFrom.UTC())
	}
	if !f.ModifiedBefore.IsZero() {
		q.add(" AND i.updated_at < ?", f.ModifiedBefore.UTC())
	}
	if len(f.Types) == 0 {
		return
	}
	q.add(" AND (")
	for i, t := range f.Types {
		if i > 0 {
			q.add(" OR ")
		}
		if t == Folder {
			q.add("i.kind = 'FOLDER'")
			continue
		}
		q.add("i.kind = 'FILE' AND (").like("i.mime_type", fileTypes[t].mime...)
		// Apps that don't know a type send this one.
		q.add(" OR (i.mime_type IS NULL OR i.mime_type IN ('', 'application/octet-stream')) AND ").like("i.search_name", fileTypes[t].names...)
		q.add(")")
	}
	q.add(")")
}
