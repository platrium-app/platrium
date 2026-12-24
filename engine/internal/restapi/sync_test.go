package restapi_test

import (
	"context"
	"testing"

	"platrium/internal/restapi"
)

func TestSyncEndpoints(t *testing.T) {
	e := newFilesEnv(t)
	roots := func() restapi.SyncRoot {
		t.Helper()
		res, err := e.api.SyncRoots(e.ctx, restapi.SyncRootsRequestObject{})
		if err != nil {
			t.Fatal(err)
		}
		ok, is := res.(restapi.SyncRoots200JSONResponse)
		if !is || len(ok.Roots) != 1 {
			t.Fatalf("roots: %#v", res)
		}
		return ok.Roots[0]
	}
	ask := func(ctx context.Context, rootID, since string, limit *int32) restapi.SyncChangesResponseObject {
		t.Helper()
		res, err := e.api.SyncChanges(ctx, restapi.SyncChangesRequestObject{RootId: rootID, Params: restapi.SyncChangesParams{Since: since, Limit: limit}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	root := roots()
	if root.Item.Id != e.drive || root.DriveId != e.drive || root.Item.Kind != restapi.Folder || root.Item.ParentId != nil {
		t.Errorf("root: %+v", root)
	}
	file := e.putOne(t, e.drive, "a.bin", 1, 1)
	e.putOne(t, e.drive, "b.bin", 2, 1)

	first, ok := ask(e.ctx, e.drive, root.Token, ptr(int32(1))).(restapi.SyncChanges200JSONResponse)
	if !ok || !first.More || len(first.Changes) != 1 {
		t.Fatalf("first page: %+v", first)
	}
	got := first.Changes[0]
	if got.Item == nil || got.Id != *file.FileId || got.Item.Name != "a.bin" || got.Item.Kind != restapi.File ||
		*got.Item.ParentId != e.drive || *got.Item.Size != size(1) || got.Item.VersionId == nil || got.Relist {
		t.Errorf("change: %+v %+v", got, got.Item)
	}
	second, ok := ask(e.ctx, e.drive, first.Next, nil).(restapi.SyncChanges200JSONResponse)
	if !ok || second.More || len(second.Changes) != 1 || second.Next != roots().Token {
		t.Errorf("second page: %+v", second)
	}

	if res, ok := ask(e.ctx, e.drive, "nonsense", nil).(restapi.SyncChanges400JSONResponse); !ok {
		t.Errorf("a bad token: %#v", res)
	}
	for _, limit := range []int32{0, 1001} {
		if res, ok := ask(e.ctx, e.drive, root.Token, &limit).(restapi.SyncChanges400JSONResponse); !ok {
			t.Errorf("limit %d: %#v", limit, res)
		}
	}
	if res, ok := ask(context.Background(), e.drive, root.Token, nil).(restapi.SyncChanges401JSONResponse); !ok {
		t.Errorf("signed out: %#v", res)
	}
	e.api.FSOps.FeedEpoch = "restored"
	if res, ok := ask(e.ctx, e.drive, root.Token, nil).(restapi.SyncChanges410JSONResponse); !ok {
		t.Errorf("another epoch: %#v", res)
	}
}
