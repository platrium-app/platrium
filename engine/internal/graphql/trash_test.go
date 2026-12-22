package graphql

import (
	"slices"
	"testing"
	"time"
)

func TestTrashThroughGraphQL(t *testing.T) {
	h := newHarness(t)
	ctx := h.as(h.alice)
	since := time.Now().Add(-time.Second)

	if _, err := h.m().DeleteItem(anonymous(), h.file); code(err) != "UNAUTHENTICATED" {
		t.Errorf("signed out: %v", err)
	}
	if _, err := h.m().DeleteItem(h.as(h.bob), h.file); code(err) != "NOT_FOUND" {
		t.Errorf("no access: %v", err)
	}
	if ok, err := h.m().DeleteItem(ctx, h.file); err != nil || !ok {
		t.Fatalf("delete: %v, %v", ok, err)
	}

	page, err := h.q().Trash(ctx, h.drive, nil, nil)
	if err != nil || len(page.Edges) != 1 || page.PageInfo.HasNextPage {
		t.Fatalf("trash: %+v, %v", page, err)
	}
	node := page.Edges[0].Node
	if node.Item.GetID() != h.file || node.TrashedBy == nil || *node.TrashedBy != h.alice || !slices.Contains(node.Item.GetMyCapabilities(), "DELETE") {
		t.Errorf("trashed item: %+v", node)
	}

	changes, err := h.q().GetChanges(ctx, h.docs, since)
	if err != nil || len(changes) != 1 {
		t.Fatalf("changes: %+v, %v", changes, err)
	}
	if c := changes[0]; c.EventType != DriveItemEventTypeDeleted || c.ItemID != h.file || c.DeletedID == nil || c.Item != nil {
		t.Errorf("change: %+v", c)
	}

	got, err := h.m().RestoreItem(ctx, h.file)
	if err != nil || got.GetID() != h.file || *got.GetParentID() != h.docs {
		t.Fatalf("restore: %+v, %v", got, err)
	}
	if page, err := h.q().Trash(ctx, h.drive, ptr(1), nil); err != nil || len(page.Edges) != 0 || page.PageInfo.EndCursor != nil {
		t.Errorf("trash after restoring: %+v, %v", page, err)
	}

	if ok, err := h.m().DeleteForever(ctx, h.file); ok || code(err) != "NOT_FOUND" {
		t.Errorf("deleting something for good that isn't in the trash: %v, %v", ok, err)
	}
	if _, err := h.m().DeleteItem(ctx, h.file); err != nil {
		t.Fatal(err)
	}
	if ok, err := h.m().DeleteForever(ctx, h.file); err != nil || !ok {
		t.Fatalf("delete forever: %v, %v", ok, err)
	}
	if page, err := h.q().Trash(ctx, h.drive, nil, nil); err != nil || len(page.Edges) != 0 {
		t.Errorf("trash after deleting for good: %+v, %v", page, err)
	}
}
