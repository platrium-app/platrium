package restapi_test

import (
	"context"
	"testing"

	"platrium/internal/auth/session"
	"platrium/internal/notifications"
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

// A device that reads the feed is remembered with how far it got, and browsers aren't.
func TestSyncRemembersDevices(t *testing.T) {
	e := newFilesEnv(t)
	sess, _ := session.FromContext(e.ctx)
	id := e.db.Device.Create().SetTenantID(sess.TenantID).SetUserID(sess.UserID).SetName("d").SetPlatform("IOS").SaveX(e.ctx).ID
	device := session.WithAuthInfo(e.ctx, session.AuthInfo{Kind: session.AuthKindDevice, DeviceID: id})
	e.api.Devices = notifications.NewDevices(e.db, nil)

	roots := func(ctx context.Context) string {
		t.Helper()
		res, err := e.api.SyncRoots(ctx, restapi.SyncRootsRequestObject{})
		if err != nil {
			t.Fatal(err)
		}
		return res.(restapi.SyncRoots200JSONResponse).Roots[0].Token
	}
	count := func() int { return e.db.DriveFollower.Query().CountX(e.ctx) }
	roots(device)
	if count() != 0 {
		t.Error("remembered a device though nothing is pushed")
	}
	e.api.Push = func(notifications.Notification) {}
	roots(e.ctx)
	if count() != 0 {
		t.Error("remembered a browser")
	}
	token := roots(device)
	start := e.db.DriveFollower.Query().OnlyX(e.ctx)
	if start.DeviceID != id || start.DriveID != e.drive || start.Seen != e.db.Drive.GetX(e.ctx, e.drive).Generation {
		t.Errorf("after the roots: %+v", start)
	}

	e.putOne(t, e.drive, "a.bin", 1, 1)
	e.putOne(t, e.drive, "b.bin", 2, 1)
	now := e.db.Drive.GetX(e.ctx, e.drive).Generation
	seen := func(want int64, what string) {
		t.Helper()
		if got := e.db.DriveFollower.Query().OnlyX(e.ctx).Seen; got != want {
			t.Errorf("%s: seen %d, want %d", what, got, want)
		}
	}
	roots(device)
	seen(start.Seen, "listing the roots again isn't reading them")
	limit := int32(1)
	res, _ := e.api.SyncChanges(device, restapi.SyncChangesRequestObject{RootId: e.drive, Params: restapi.SyncChangesParams{Since: token, Limit: &limit}})
	seen(start.Seen, "the first page")
	next := res.(restapi.SyncChanges200JSONResponse).Next
	if _, err := e.api.SyncChanges(device, restapi.SyncChangesRequestObject{RootId: e.drive, Params: restapi.SyncChangesParams{Since: next}}); err != nil {
		t.Fatal(err)
	}
	seen(now, "the last page")
}
