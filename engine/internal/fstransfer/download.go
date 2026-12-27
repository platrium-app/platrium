package fstransfer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"

	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/fileversion"
)

// Limits on a bulk download listing.
const (
	// MaxDownloadSelection is how many items one download may start from.
	MaxDownloadSelection = 1000
	// DefaultListLimit and MaxListLimit bound the entries in one page.
	DefaultListLimit = 500
	MaxListLimit     = 1000
	// maxDownloadDepth bounds how deep a folder is followed, which also bounds the cursor.
	maxDownloadDepth = 64
)

// DownloadSelection is one thing the caller picked: a file or a folder.
type DownloadSelection struct {
	ID string
	// VersionID picks an older version of a file. It means nothing for a folder.
	VersionID string
}

// DownloadEntry is one file or folder in a listing.
type DownloadEntry struct {
	Kind EntryKind
	// Path is relative to the selection, "/"-separated: "Photos/Trip/beach.jpg".
	// Names are not unique, so two entries may share a path; whoever writes the
	// files out gives them distinct names.
	Path string
	// File is set for a file, as of the version to download.
	File *fsops.File
}

// DownloadListing is one page of a download.
type DownloadListing struct {
	Entries []DownloadEntry
	// NextCursor continues the listing. Empty means it is complete.
	NextCursor string
	// Skipped counts files and folders the caller can see but may not download,
	// or that were too deep to follow. They are left out of Entries.
	Skipped int
}

// listFrame is a point in the walk: the selection itself, or a folder.
type listFrame struct {
	Root  bool   `json:"r,omitempty"`
	Index int    `json:"i,omitempty"` // next selection item, for the root frame
	ID    string `json:"d,omitempty"` // the folder
	After string `json:"a,omitempty"` // last child already listed
	Path  string `json:"p,omitempty"`
}

type listCursor struct {
	Stack []listFrame `json:"s"`
}

func encodeCursor(stack []listFrame) string {
	raw, _ := json.Marshal(listCursor{Stack: stack})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(s string) ([]listFrame, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed cursor", fsops.ErrInvalid)
	}
	var c listCursor
	if err := json.Unmarshal(raw, &c); err != nil || len(c.Stack) == 0 || len(c.Stack) > maxDownloadDepth+2 {
		return nil, fmt.Errorf("%w: malformed cursor", fsops.ErrInvalid)
	}
	return c.Stack, nil
}

// ListForDownload lists what downloading a selection of files and folders
// means, a page at a time: every file under it (as of the version a ticket will
// pin) with its path, and every folder, so empty ones can be recreated.
//
// It keeps no state. The cursor is the traversal stack, and every page checks
// access again, so access removed between pages takes effect. Authorization is
// one pass per page of children, not one per file. Requires DOWNLOAD on each
// file and LIST on each folder; what the caller cannot see is left out
// without a trace, and what they can see but not download is counted in Skipped.
//
// An anonymous caller (a public link) may list exactly one file.
func (f *Transfers) ListForDownload(ctx context.Context, p authz.Principal, items []DownloadSelection, cursor string, limit int) (*DownloadListing, error) {
	if n := len(items); n == 0 || n > MaxDownloadSelection {
		return nil, fmt.Errorf("%w: a download starts from 1 to %d items, got %d", fsops.ErrInvalid, MaxDownloadSelection, n)
	}
	if limit <= 0 {
		limit = DefaultListLimit
	}
	limit = min(limit, MaxListLimit)

	if p.IsAnonymous() {
		return f.listAnonymous(ctx, p, items, cursor)
	}
	if err := fsops.RequireActor(p); err != nil {
		return nil, err
	}

	// The same item picked twice is listed once.
	var sel []DownloadSelection
	seen := map[string]bool{}
	for _, it := range items {
		if !seen[it.ID] {
			seen[it.ID] = true
			sel = append(sel, it)
		}
	}

	var stack []listFrame
	if cursor == "" {
		stack = []listFrame{{Root: true}}
	} else {
		var err error
		if stack, err = decodeCursor(cursor); err != nil {
			return nil, err
		}
	}

	out := &DownloadListing{}
	// Folders in the cursor must still be listable by this caller.
	if err := f.recheckFrames(ctx, p, &stack, out); err != nil {
		return nil, err
	}

	for len(stack) > 0 && len(out.Entries) < limit {
		top := &stack[len(stack)-1]
		remaining := limit - len(out.Entries)
		if top.Root {
			pushed, done, err := f.listRoot(ctx, p, sel, top, remaining, out)
			if err != nil {
				return nil, err
			}
			if done {
				stack = stack[:len(stack)-1]
			}
			stack = appendReversed(stack, pushed)
			continue
		}
		pushed, done, err := f.listFolder(ctx, p, top, remaining, len(stack), out)
		if err != nil {
			return nil, err
		}
		if done {
			stack = stack[:len(stack)-1]
		}
		stack = appendReversed(stack, pushed)
	}

	if len(stack) > 0 {
		out.NextCursor = encodeCursor(stack)
	}
	// Nothing at all to offer on the first page reads as a missing item.
	if len(out.Entries) == 0 && cursor == "" && out.NextCursor == "" {
		return nil, fmt.Errorf("%w: nothing to download here or access denied", fsops.ErrNotFound)
	}
	return out, nil
}

// appendReversed pushes frames so that the first of them is on top and is walked first.
func appendReversed(stack, pushed []listFrame) []listFrame {
	for i := len(pushed) - 1; i >= 0; i-- {
		stack = append(stack, pushed[i])
	}
	return stack
}

// recheckFrames drops folder frames the caller can no longer list.
func (f *Transfers) recheckFrames(ctx context.Context, p authz.Principal, stack *[]listFrame, out *DownloadListing) error {
	var ids []string
	for _, fr := range *stack {
		if !fr.Root {
			ids = append(ids, fr.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	caps, err := f.authz.CapsMany(ctx, p, ids)
	if err != nil {
		return err
	}
	kept := (*stack)[:0]
	for _, fr := range *stack {
		if !fr.Root && !caps[fr.ID].Has(authz.CapList) {
			out.Skipped++
			continue
		}
		kept = append(kept, fr)
	}
	*stack = kept
	return nil
}

// listRoot lists a batch of the selection's own items.
func (f *Transfers) listRoot(ctx context.Context, p authz.Principal, sel []DownloadSelection, fr *listFrame, remaining int, out *DownloadListing) (pushed []listFrame, done bool, err error) {
	ids := make([]string, len(sel))
	for i, s := range sel {
		ids[i] = s.ID
	}
	rows, err := f.db.DriveItem.Query().Where(driveitem.IDIn(ids...), driveitem.TenantID(p.TenantID)).All(ctx)
	if err != nil {
		return nil, false, err
	}
	byID := make(map[string]*ent.DriveItem, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	caps, err := f.authz.CapsMany(ctx, p, ids)
	if err != nil {
		return nil, false, err
	}

	var wantVersions []string
	var batch []int
	for i := fr.Index; i < len(sel) && len(batch) < remaining; i++ {
		batch = append(batch, i)
	}
	for _, i := range batch {
		if sel[i].VersionID != "" {
			wantVersions = append(wantVersions, sel[i].VersionID)
		}
	}
	versions, err := f.versionsByID(ctx, p.TenantID, wantVersions)
	if err != nil {
		return nil, false, err
	}
	var currentIDs []string
	for _, i := range batch {
		if row := byID[sel[i].ID]; row != nil && row.Kind == driveitem.KindFILE && sel[i].VersionID == "" && row.CurrentVersionID != nil {
			currentIDs = append(currentIDs, *row.CurrentVersionID)
		}
	}
	current, err := f.versionsByID(ctx, p.TenantID, currentIDs)
	if err != nil {
		return nil, false, err
	}

	for _, i := range batch {
		fr.Index = i + 1
		s := sel[i]
		row := byID[s.ID]
		if row == nil || caps[s.ID] == 0 {
			out.Skipped++ // not there, or not visible: indistinguishable on purpose
			_ = f.files.Deny(ctx, s.ID, 0, authz.CapView, "item")
			continue
		}
		switch row.Kind {
		case driveitem.KindFILE:
			if f.files.Deny(ctx, s.ID, caps[s.ID], authz.CapDownload, "item") != nil {
				out.Skipped++
				continue
			}
			var v *ent.FileVersion
			if s.VersionID != "" {
				v = versions[s.VersionID]
				if v != nil && v.FileID != row.ID {
					v = nil
				}
			} else if row.CurrentVersionID != nil {
				v = current[*row.CurrentVersionID]
			}
			if v == nil {
				out.Skipped++
				continue
			}
			file, err := fsops.FileFromEnt(row, v, caps[s.ID])
			if err != nil {
				return nil, false, err
			}
			out.Entries = append(out.Entries, DownloadEntry{Kind: EntryFile, Path: row.Name, File: file})
		case driveitem.KindFOLDER:
			if f.files.Deny(ctx, s.ID, caps[s.ID], authz.CapList, "item") != nil {
				out.Skipped++
				continue
			}
			out.Entries = append(out.Entries, DownloadEntry{Kind: EntryFolder, Path: row.Name})
			pushed = append(pushed, listFrame{ID: row.ID, Path: row.Name})
		}
	}
	return pushed, fr.Index >= len(sel), nil
}

// listFolder lists a batch of one folder's children.
func (f *Transfers) listFolder(ctx context.Context, p authz.Principal, fr *listFrame, remaining, depth int, out *DownloadListing) (pushed []listFrame, done bool, err error) {
	q := f.db.DriveItem.Query().
		Where(driveitem.ParentID(fr.ID), driveitem.TenantID(p.TenantID), driveitem.TrashedAtIsNil()).
		Order(driveitem.ByID()).
		Limit(remaining)
	if fr.After != "" {
		q = q.Where(driveitem.IDGT(fr.After))
	}
	children, err := q.All(ctx)
	if err != nil {
		return nil, false, err
	}
	if len(children) == 0 {
		return nil, true, nil
	}
	fr.After = children[len(children)-1].ID

	ids := make([]string, len(children))
	var versionIDs []string
	for i, c := range children {
		ids[i] = c.ID
		if c.Kind == driveitem.KindFILE && c.CurrentVersionID != nil {
			versionIDs = append(versionIDs, *c.CurrentVersionID)
		}
	}
	caps, err := f.authz.CapsMany(ctx, p, ids)
	if err != nil {
		return nil, false, err
	}
	versions, err := f.versionsByID(ctx, p.TenantID, versionIDs)
	if err != nil {
		return nil, false, err
	}

	for _, c := range children {
		cp := caps[c.ID]
		if cp == 0 {
			continue // not visible to this caller
		}
		path := fr.Path + "/" + c.Name
		switch c.Kind {
		case driveitem.KindFILE:
			if !cp.Has(authz.CapDownload) || c.CurrentVersionID == nil || versions[*c.CurrentVersionID] == nil {
				out.Skipped++
				continue
			}
			file, err := fsops.FileFromEnt(c, versions[*c.CurrentVersionID], cp)
			if err != nil {
				return nil, false, err
			}
			out.Entries = append(out.Entries, DownloadEntry{Kind: EntryFile, Path: path, File: file})
		case driveitem.KindFOLDER:
			if !cp.Has(authz.CapList) || depth > maxDownloadDepth {
				out.Skipped++
				continue
			}
			out.Entries = append(out.Entries, DownloadEntry{Kind: EntryFolder, Path: path})
			pushed = append(pushed, listFrame{ID: c.ID, Path: path})
		}
	}
	return pushed, len(children) < remaining, nil
}

// versionsByID loads version rows by ID within a tenant.
func (f *Transfers) versionsByID(ctx context.Context, tenantID string, ids []string) (map[string]*ent.FileVersion, error) {
	out := make(map[string]*ent.FileVersion, len(ids))
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	for chunk := range slices.Chunk(ids, 500) {
		rows, err := f.db.FileVersion.Query().Where(fileversion.IDIn(chunk...), fileversion.TenantID(tenantID)).All(ctx)
		if err != nil {
			return nil, err
		}
		for _, v := range rows {
			out[v.ID] = v
		}
	}
	return out, nil
}

// listAnonymous serves a public link: one file, one page, no folders.
func (f *Transfers) listAnonymous(ctx context.Context, p authz.Principal, items []DownloadSelection, cursor string) (*DownloadListing, error) {
	if len(items) != 1 || cursor != "" {
		return nil, fmt.Errorf("%w: sign in to download more than one file", fsops.ErrForbidden)
	}
	file, err := f.files.GetFileForDownload(ctx, p, items[0].ID, items[0].VersionID)
	if err != nil {
		return nil, err
	}
	return &DownloadListing{Entries: []DownloadEntry{{Kind: EntryFile, Path: file.Name, File: file}}}, nil
}
