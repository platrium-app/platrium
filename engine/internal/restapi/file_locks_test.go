package restapi_test

import "testing"

func TestFileLocksOverREST(t *testing.T) {
	e := newTokenEnv(t)
	mine, other := *e.file.FileId, *e.other.FileId
	ask := func(id, lock, replaces string) map[string]any {
		body := map[string]any{"file_id": id, "lock_id": lock, "holder": "Editor"}
		if replaces != "" {
			body["replaces"] = replaces
		}
		return body
	}
	of := func(out map[string]any) string {
		lock, _ := out["lock"].(map[string]any)
		id, _ := lock["lock_id"].(string)
		return id
	}
	path := "/files/lock?file_id=" + mine

	// The user's own sign-in and a file token work on the same lock.
	r, w := e.reader(t), e.writer(t)
	if status, out := e.user.do("GET", path, nil); status != 200 || out["lock"] != nil {
		t.Errorf("no lock yet: %d %v", status, out)
	}
	status, out := w.do("POST", "/files/lock", ask(mine, "a", ""))
	lock, _ := out["lock"].(map[string]any)
	if status != 200 || lock["user_id"] != e.userID || lock["holder"] != "Editor" || lock["base_version_id"] != *e.file.VersionId || lock["ends_at"] == nil {
		t.Fatalf("take: %d %v", status, out)
	}
	for name, as := range map[string]*client{"the user": e.user, "a reader": r, "a writer": w} {
		if status, out := as.do("GET", path, nil); status != 200 || of(out) != "a" {
			t.Errorf("%s reads: %d %v", name, status, out)
		}
	}
	if status, out := e.user.do("POST", "/files/lock", ask(mine, "b", "")); status != 409 || of(out) != "a" {
		t.Errorf("take a locked file: %d %v", status, out)
	}
	if status, out := e.user.do("POST", "/files/lock", ask(mine, "b", "a")); status != 200 || of(out) != "b" {
		t.Errorf("replace: %d %v", status, out)
	}

	// Saving with it.
	save := func(lock string) map[string]any {
		_, out := w.do("POST", "/files/uploadsession/init", upload(map[string]any{"ref": "0", "kind": "file", "file_id": mine, "file_size": 0, "lock_id": lock}))
		plan := first(out, "entries")
		if plan["ticket"] == nil {
			return plan
		}
		_, out = w.do("POST", "/files/uploadsession/commit", map[string]any{"files": []any{map[string]any{"ticket": plan["ticket"], "chunks": []any{}}}})
		return first(out, "results")
	}
	if got := save("a"); got["error_code"] != "conflict" {
		t.Errorf("save with a lock that was replaced: %v", got)
	}
	saved := save("b")
	if _, out := w.do("GET", path, nil); saved["ok"] != true || out["lock"].(map[string]any)["base_version_id"] != saved["version_id"] {
		t.Errorf("saved %v, and the lock is %v", saved, out)
	}

	if status, out := w.do("DELETE", path+"&lock_id=a", nil); status != 409 || of(out) != "b" {
		t.Errorf("release another lock: %d %v", status, out)
	}
	if status, _ := w.do("DELETE", path+"&lock_id=b", nil); status != 204 {
		t.Errorf("release: %d", status)
	}
	if status, out := w.do("DELETE", path+"&lock_id=b", nil); status != 409 || out["lock"] != nil {
		t.Errorf("release twice: %d %v", status, out)
	}

	for name, try := range map[string]struct {
		as     *client
		body   map[string]any
		status int
	}{
		"a visitor":        {e.as(""), ask(mine, "a", ""), 401},
		"for reading only": {r, ask(mine, "a", ""), 403},
		"another file":     {w, ask(other, "a", ""), 404},
		"no lock ID":       {w, ask(mine, "", ""), 400},
		"no file":          {e.user, ask("", "a", ""), 404},
	} {
		if status, out := try.as.do("POST", "/files/lock", try.body); status != try.status {
			t.Errorf("%s: %d %v", name, status, out)
		}
	}
	for name, try := range map[string]struct {
		as     *client
		status int
	}{"a visitor": {e.as(""), 401}, "a token for another file": {w, 404}} {
		if status, _ := try.as.do("GET", "/files/lock?file_id="+other, nil); status != try.status {
			t.Errorf("%s reads: %d", name, status)
		}
	}
	if status, _ := r.do("DELETE", path+"&lock_id=a", nil); status != 403 {
		t.Errorf("released with a token for reading: %d", status)
	}
}
