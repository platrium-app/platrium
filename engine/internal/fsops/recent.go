package fsops

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"entgo.io/ent/dialect/sql"

	"platrium/internal/authz"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/recentitem"
)

// maxRecent is how many files are remembered for a user.
const maxRecent = 500

// RecentFile is a file that a user opened or edited.
type RecentFile struct {
	Item *DriveItemRecord
	At   time.Time
	// Edited is true if they last saved a version, and false if they last opened it.
	Edited bool
	// Cursor is where the list goes on after this file.
	Cursor string
}

// NoteOpened remembers that a user opened a file. Requires VIEW.
func (f *FSOps) NoteOpened(ctx context.Context, p authz.Principal, fileID string) error {
	if err := f.Require(ctx, p, fileID, authz.CapView); err != nil {
		return err
	}
	isFile, err := f.db.DriveItem.Query().Where(driveitem.ID(fileID), driveitem.KindEQ(driveitem.KindFILE)).Exist(ctx)
	if err != nil {
		return err
	}
	if !isFile {
		return fmt.Errorf("%w: only files are remembered", ErrInvalid)
	}
	return f.noteRecent(ctx, p.UserID, fileID, false)
}

func (f *FSOps) noteRecent(ctx context.Context, userID, fileID string, edited bool) error {
	now := time.Now().UnixMicro()
	update := func() (int, error) {
		return f.db.RecentItem.Update().Where(recentitem.UserID(userID), recentitem.ItemID(fileID)).
			SetAt(now).SetEdited(edited).Save(ctx)
	}
	n, err := update()
	if err != nil {
		return fmt.Errorf("failed to remember a file: %w", err)
	}
	if n > 0 {
		return nil
	}
	err = f.db.RecentItem.Create().SetUserID(userID).SetItemID(fileID).SetAt(now).SetEdited(edited).Exec(ctx)
	if ent.IsConstraintError(err) { // another request was faster
		_, err = update()
	}
	if err != nil {
		return fmt.Errorf("failed to remember a file: %w", err)
	}

	// The list only gets longer here, so this is where it is kept short.
	oldest, err := f.db.RecentItem.Query().Where(recentitem.UserID(userID)).
		Order(recentitem.ByAt(sql.OrderDesc()), recentitem.ByID(sql.OrderDesc())).
		Offset(maxRecent).Limit(1).All(ctx)
	if err == nil && len(oldest) > 0 {
		_, err = f.db.RecentItem.Delete().Where(recentitem.UserID(userID), recentitem.AtLTE(oldest[0].At)).Exec(ctx)
	}
	if err != nil {
		return fmt.Errorf("failed to shorten the list of recent files: %w", err)
	}
	return nil
}

// noteEdited is noteRecent for a version that is saved already, so it can't fail that.
func (f *FSOps) noteEdited(ctx context.Context, userID, fileID string) {
	if userID == "" {
		return
	}
	if err := f.noteRecent(ctx, userID, fileID, true); err != nil {
		log.Printf("recent files: %v", err)
	}
}

// RecentFiles lists what a user opened or edited, the latest first. It leaves out what they
// can't open any more, and still fills the page.
func (f *FSOps) RecentFiles(ctx context.Context, p authz.Principal, limit int, after string) ([]*RecentFile, error) {
	if err := RequireActor(p); err != nil {
		return nil, err
	}
	out := make([]*RecentFile, 0, limit)
	batch := max(limit, listBatch)
	for len(out) < limit {
		q := f.db.RecentItem.Query().Where(recentitem.UserID(p.UserID))
		if after != "" {
			atText, id, ok := strings.Cut(after, "_")
			at, err := strconv.ParseInt(atText, 10, 64)
			if !ok || err != nil {
				return nil, fmt.Errorf("%w: bad cursor", ErrInvalid)
			}
			q = q.Where(recentitem.Or(recentitem.AtLT(at), recentitem.And(recentitem.At(at), recentitem.IDLT(id))))
		}
		rows, err := q.Order(recentitem.ByAt(sql.OrderDesc()), recentitem.ByID(sql.OrderDesc())).Limit(batch).All(ctx)
		if err != nil {
			return nil, fmt.Errorf("failed to list recent files: %w", err)
		}
		ids := make([]string, len(rows))
		for i, r := range rows {
			ids[i] = r.ItemID
		}
		items, err := f.GetItems(ctx, p, ids)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]*DriveItemRecord, len(items))
		for _, it := range items {
			byID[it.ID] = it
		}
		for _, r := range rows {
			after = fmt.Sprintf("%d_%s", r.At, r.ID)
			if it := byID[r.ItemID]; it != nil && it.Caps.Has(authz.CapView) && len(out) < limit {
				out = append(out, &RecentFile{Item: it, At: time.UnixMicro(r.At).UTC(), Edited: r.Edited, Cursor: after})
			}
		}
		if len(rows) < batch {
			break
		}
	}
	return out, nil
}
