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

	if _, err := h.m().DeleteItems(anonymous(), []string{h.file}); code(err) != "UNAUTHENTICATED" {
		t.Errorf("signed out: %v", err)
	}
	if failed, err := h.m().DeleteItems(h.as(h.bob), []string{h.file}); err != nil || len(failed) != 1 || failed[0].Code != "NOT_FOUND" {
		t.Errorf("no access: %+v, %v", failed, err)
	}
	// One that can't be deleted doesn't hold up the other.
	failed, err := h.m().DeleteItems(ctx, []string{h.drive, h.file})
	if err != nil || len(failed) != 1 || failed[0].ID != h.drive || failed[0].Code != "BAD_REQUEST" {
		t.Fatalf("delete: %+v, %v", failed, err)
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
	if c := changes[0]; c.EventType != DriveItemEventTypeDeleted || c.ItemID != h.file || !slices.Equal(c.DeletedIds, []string{h.file}) || c.Item != nil {
		t.Errorf("change: %+v", c)
	}

	if failed, err := h.m().RestoreItems(ctx, []string{h.file}); err != nil || len(failed) != 0 {
		t.Fatalf("restore: %+v, %v", failed, err)
	}
	if got, err := h.q().Item(ctx, h.file); err != nil || *got.GetParentID() != h.docs {
		t.Errorf("after restoring: %+v, %v", got, err)
	}
	if page, err := h.q().Trash(ctx, h.drive, ptr(1), nil); err != nil || len(page.Edges) != 0 || page.PageInfo.EndCursor != nil {
		t.Errorf("trash after restoring: %+v, %v", page, err)
	}

	if failed, err := h.m().DeleteForever(ctx, []string{h.file}); err != nil || len(failed) != 1 || failed[0].Code != "NOT_FOUND" {
		t.Errorf("deleting something for good that isn't in the trash: %+v, %v", failed, err)
	}
	if _, err := h.m().DeleteItems(ctx, []string{h.file}); err != nil {
		t.Fatal(err)
	}
	if failed, err := h.m().DeleteForever(ctx, []string{h.file}); err != nil || len(failed) != 0 {
		t.Fatalf("delete forever: %+v, %v", failed, err)
	}
	if page, err := h.q().Trash(ctx, h.drive, nil, nil); err != nil || len(page.Edges) != 0 {
		t.Errorf("trash after deleting for good: %+v, %v", page, err)
	}
}
