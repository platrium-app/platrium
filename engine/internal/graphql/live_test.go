package graphql

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func heard(t *testing.T, ch <-chan []string, want ...string) {
	t.Helper()
	slices.Sort(want)
	select {
	case got, open := <-ch:
		if !open || !slices.Equal(got, want) {
			t.Fatalf("heard %v (open: %v), want %v", got, open, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("heard nothing, want %v", want)
	}
}

func silent(t *testing.T, ch <-chan []string) {
	t.Helper()
	select {
	case got, open := <-ch:
		t.Fatalf("heard %v (open: %v)", got, open)
	case <-time.After(liveInterval + 300*time.Millisecond):
	}
}

func (h *harness) listen(t *testing.T, user string, roots ...string) <-chan []string {
	t.Helper()
	ctx, cancel := context.WithCancel(h.as(user))
	t.Cleanup(cancel)
	ch, err := (&subscriptionResolver{h.r}).RootsChanged(ctx, roots)
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func (h *harness) rename(t *testing.T, name string) {
	t.Helper()
	if _, err := h.m().RenameItem(h.as(h.alice), h.file, name); err != nil {
		t.Fatal(err)
	}
}

func TestEverybodyWithAccessHearsOfAChange(t *testing.T) {
	h := newHarness(t)
	if _, err := h.m().ShareItem(h.as(h.alice), ShareInput{ItemID: h.docs, SubjectType: "user", SubjectID: h.bob, Role: "viewer"}); err != nil {
		t.Fatal(err)
	}
	alice, bob, carol := h.listen(t, h.alice, h.drive), h.listen(t, h.bob, h.docs), h.listen(t, h.carol, h.docs, h.drive)
	// The first message has everything, whether or not it can be opened.
	heard(t, alice, h.drive)
	heard(t, bob, h.docs)
	heard(t, carol, h.docs, h.drive)

	h.rename(t, "b.txt")
	heard(t, alice, h.drive)
	heard(t, bob, h.docs)
	silent(t, carol)
}

func TestABurstIsOneMessage(t *testing.T) {
	h := newHarness(t)
	ch := h.listen(t, h.alice, h.drive)
	heard(t, ch, h.drive)
	for _, name := range []string{"1", "2", "3", "4", "5"} {
		h.rename(t, name)
	}
	heard(t, ch, h.drive)
	silent(t, ch)
}

func TestWhoLosesAccessIsToldOnceMore(t *testing.T) {
	h := newHarness(t)
	grant, err := h.m().ShareItem(h.as(h.alice), ShareInput{ItemID: h.docs, SubjectType: "user", SubjectID: h.bob, Role: "viewer"})
	if err != nil {
		t.Fatal(err)
	}
	ch := h.listen(t, h.bob, h.docs)
	heard(t, ch, h.docs)
	if _, err := h.m().RevokeAccess(h.as(h.alice), grant.ID); err != nil {
		t.Fatal(err)
	}
	heard(t, ch, h.docs)
	h.rename(t, "secret.txt")
	silent(t, ch)
}

func TestAnOpenConnectionEndsWithTheSignIn(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, h *harness){
		"signed out": func(t *testing.T, h *harness) {
			h.r.SignedIn = func(context.Context) error { return errors.New("signed out") }
		},
		"disabled": func(t *testing.T, h *harness) {
			if err := h.db.User.UpdateOneID(h.alice).SetDisabledAt(time.Now()).Exec(t.Context()); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			ch := h.listen(t, h.alice, h.drive)
			heard(t, ch, h.drive)
			end(t, h)
			h.db.DriveChanged(h.drive, 99)
			select {
			case got, open := <-ch:
				if open {
					t.Fatalf("still heard %v", got)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the connection stayed open")
			}
		})
	}
}

func TestFollowingNeedsRootsAndASignIn(t *testing.T) {
	h := newHarness(t)
	s := &subscriptionResolver{h.r}
	if _, err := s.RootsChanged(anonymous(), []string{h.drive}); code(err) != "UNAUTHENTICATED" {
		t.Errorf("anonymous: %v", err)
	}
	for _, ids := range [][]string{nil, make([]string, maxFollowed+1)} {
		if _, err := s.RootsChanged(h.as(h.alice), ids); err == nil {
			t.Errorf("%d roots were taken", len(ids))
		}
	}
}
