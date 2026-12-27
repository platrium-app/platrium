package fsops

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"entgo.io/ent/dialect/sql"

	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/predicate"
	"platrium/pkg/names"
)

// ItemSort is what the items of a folder are sorted by.
type ItemSort string

const (
	SortName      ItemSort = "NAME"
	SortUpdatedAt ItemSort = "UPDATED_AT"
	SortSize      ItemSort = "SIZE"
)

// Listing is one page of a folder.
type Listing struct {
	// Kind leaves only folders or only files, if set.
	Kind string
	// Sort puts folders first, and has each kind in this order. Without one, items come
	// by ID, which is the fastest.
	Sort       ItemSort
	Descending bool
	Limit      int
	// After is the Cursor of the last item of the previous page.
	After string
}

// place is where an item is in a sorted folder.
type place struct {
	Sort ItemSort  `json:"s,omitempty"`
	Kind string    `json:"k,omitempty"`
	Name string    `json:"n,omitempty"`
	At   time.Time `json:"t,omitzero"`
	Size int64     `json:"b,omitempty"`
	ID   string    `json:"i"`
}

func placeOf(r *ent.DriveItem) place {
	return place{Kind: string(r.Kind), Name: r.SearchName, At: r.UpdatedAt, Size: deref(r.Size), ID: r.ID}
}

// Cursor is where the page after an item starts.
func (l Listing) Cursor(r *DriveItemRecord) string {
	if l.Sort == "" {
		return r.ID
	}
	at := place{Sort: l.Sort, Kind: r.Kind, ID: r.ID}
	switch l.orderOf(r.Kind).field {
	case driveitem.FieldUpdatedAt:
		at.At = r.UpdatedAt
	case driveitem.FieldSize:
		at.Size = deref(r.Size)
	default:
		at.Name = names.Normalize(r.Name)
	}
	b, _ := json.Marshal(at)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (l Listing) parseCursor() (*place, error) {
	switch {
	case l.After == "":
		return nil, nil
	case l.Sort == "":
		return &place{Kind: l.Kind, ID: l.After}, nil
	}
	var at place
	b, err := base64.RawURLEncoding.DecodeString(l.After)
	if err == nil {
		err = json.Unmarshal(b, &at)
	}
	if err != nil || at.Sort != l.Sort || at.Kind != KindFolder && at.Kind != KindFile || l.Kind != "" && at.Kind != l.Kind {
		return nil, fmt.Errorf("%w: bad cursor", ErrInvalid)
	}
	return &at, nil
}

// kinds are read one after the other. An empty one stands for both, mixed.
func (l Listing) kinds() []string {
	if l.Sort == "" || l.Kind != "" {
		return []string{l.Kind}
	}
	return []string{KindFolder, KindFile}
}

// itemOrder has items by a column, and by ID where that is the same.
type itemOrder struct {
	field string
	desc  bool
}

func (l Listing) orderOf(kind string) itemOrder {
	switch {
	case l.Sort == "":
		return itemOrder{field: driveitem.FieldID}
	case l.Sort == SortUpdatedAt:
		return itemOrder{driveitem.FieldUpdatedAt, l.Descending}
	case l.Sort == SortSize && kind == KindFile:
		return itemOrder{driveitem.FieldSize, l.Descending}
	case l.Sort == SortSize: // folders have none
		return itemOrder{field: driveitem.FieldSearchName}
	}
	return itemOrder{driveitem.FieldSearchName, l.Descending}
}

func (o itemOrder) by() []driveitem.OrderOption {
	dir := sql.OrderAsc()
	if o.desc {
		dir = sql.OrderDesc()
	}
	id := driveitem.ByID(dir)
	if o.field == driveitem.FieldID {
		return []driveitem.OrderOption{id}
	}
	return []driveitem.OrderOption{sql.OrderByField(o.field, dir).ToFunc(), id}
}

func (o itemOrder) after(at place) predicate.DriveItem {
	past, from := sql.GT, sql.GTE
	if o.desc {
		past, from = sql.LT, sql.LTE
	}
	var v any
	switch o.field {
	case driveitem.FieldID:
		return driveitem.IDGT(at.ID)
	case driveitem.FieldUpdatedAt:
		v = at.At
	case driveitem.FieldSize:
		v = at.Size
	default:
		v = at.Name
	}
	return func(s *sql.Selector) {
		// The first part is what an index can use.
		s.Where(sql.And(from(s.C(o.field), v), sql.Or(past(s.C(o.field), v), past(s.C(driveitem.FieldID), at.ID))))
	}
}
