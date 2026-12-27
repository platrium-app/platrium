package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"slices"
	"strings"
	"time"

	"platrium/internal/audit"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/ent/drive"
	"platrium/internal/infra/db/ent/driveitem"
	"platrium/internal/infra/db/ent/fileversion"
	"platrium/internal/infra/db/ent/user"
	"platrium/internal/infra/storage"
	"platrium/internal/restapi"
)

// call is route for an answer with a type.
func call[T any](s *server, route string, body any, want ...audit.Action) (out T) {
	s.t.Helper()
	method, path, _ := strings.Cut(route, " ")
	_, raw := s.request(method, path, body, http.StatusOK)
	s.record(route, want...)
	if err := json.Unmarshal(raw, &out); err != nil {
		s.t.Fatalf("%s: %v", raw, err)
	}
	return out
}

// save uploads one file as programs do.
func (s *server) save(entry restapi.FilesUploadEntry, content string, want audit.Action) (fileID, versionID string) {
	s.t.Helper()
	size, last := int64(len(content)), true
	entry.Ref, entry.Kind, entry.FileSize = "f", "file", &size
	plan := call[restapi.FilesUploadSessionInitResponse](s, "POST /api/files/uploadsession/init",
		restapi.FilesUploadSessionInitRequest{Entries: []restapi.FilesUploadEntry{entry}}).Entries[0]
	if plan.Ticket == nil {
		s.t.Fatalf("%s can't be uploaded: %s", content, *plan.Error)
	}
	s.secret(*plan.Ticket)
	sum := sha256.Sum256([]byte(content))
	hash := hex.EncodeToString(sum[:])
	chunks := call[restapi.FilesUploadSessionChunksResponse](s, "POST /api/files/uploadsession/chunks", restapi.FilesUploadSessionChunksRequest{
		Items: []restapi.FilesUploadChunksItem{{Ticket: *plan.Ticket, Hashes: []string{hash}, ContainsEofChunk: &last}},
	})
	if to, needed := chunks.Uploads[hash]; needed {
		put, _ := http.NewRequestWithContext(s.t.Context(), http.MethodPut, to.Url, bytes.NewReader([]byte(content)))
		for name, value := range to.Headers {
			put.Header.Set(name, value)
		}
		res, err := http.DefaultClient.Do(put)
		if err != nil {
			s.t.Fatal(err)
		}
		if _ = res.Body.Close(); res.StatusCode >= 300 {
			s.t.Fatal(res.Status)
		}
	}
	saved := call[restapi.FilesUploadSessionCommitResponse](s, "POST /api/files/uploadsession/commit", restapi.FilesUploadSessionCommitRequest{
		Files: []restapi.FilesUploadCommitItem{{Ticket: *plan.Ticket, Chunks: []restapi.FilesUploadSessionCommitChunk{{Hash: hash, Receipt: chunks.Items[0].Receipts[hash]}}}},
	}, want).Results[0]
	if !saved.Ok {
		s.t.Fatalf("%s was not saved: %s", content, *saved.Error)
	}
	return *saved.FileId, *saved.VersionId
}

func (s *server) open(fileID string, want ...audit.Action) {
	s.t.Helper()
	const route = "POST /api/files/downloadsession/init"
	got := call[restapi.FilesDownloadSessionInitResponse](s, route, restapi.FilesDownloadSessionInitRequest{Items: []restapi.FilesDownloadSelection{{Id: fileID}}}, want...)
	for _, e := range got.Entries {
		s.secret(*e.Ticket)
	}
}

// refused does something that isn't allowed, and returns the event about it.
func (s *server) refused(document string, action audit.Action) audit.Event {
	s.t.Helper()
	if _, errors := s.ask(document); errors == "" {
		s.t.Errorf("%s worked", document)
	}
	events := slices.DeleteFunc(s.take(), func(e audit.Event) bool { return e.Actor == audit.System })
	if len(events) != 1 || events[0].Action != action || events[0].Outcome != audit.Refused || events[0].Reason == "" {
		s.t.Fatalf("%s recorded %+v", document, events)
	}
	return events[0]
}

// as does something as somebody else, who has a browser of their own.
func (s *server) as(do func()) {
	before, bearer := s.http, s.bearer
	defer func() { s.http, s.bearer = before, bearer }()
	browser := *before
	browser.Jar, _ = cookiejar.New(nil)
	s.http, s.bearer = &browser, ""
	do()
}

func (s *server) files() {
	ctx := s.t.Context()
	mine := s.DB.Drive.Query().Where(drive.HasOwnerWith(user.Email(email))).OnlyIDX(ctx)
	folder := s.mutate(fmt.Sprintf(`createFolder(parentId: %q, name: "Plans") { id }`, mine), audit.FolderCreated)
	name := "Budget.docx"
	file, first := s.save(restapi.FilesUploadEntry{ParentId: &folder, Name: &name}, "one", audit.FileCreated)
	s.save(restapi.FilesUploadEntry{FileId: &file, BaseVersionId: &first}, "two", audit.FileSaved)
	s.open(file, audit.FileOpened)
	s.open(file) // again

	s.mutate(fmt.Sprintf(`renameItem(id: %q, newName: "Budget 2027.docx") { id }`, file), audit.ItemRenamed)
	s.mutate(fmt.Sprintf(`renameItem(id: %q, newName: "Budget 2027.docx") { id }`, file)) // as it is already
	s.mutate(fmt.Sprintf(`setFolderColor(id: %q, color: RED) { id }`, folder), audit.FolderColored)
	copied := s.mutate(fmt.Sprintf(`copyFile(fileId: %q, newParentId: %q, newName: "Copy.docx") { id }`, file, folder), audit.FileCopied)
	s.mutate(fmt.Sprintf(`moveItem(id: %q, newParentId: %q) { id }`, copied, mine), audit.ItemMoved)
	s.mutate(fmt.Sprintf(`renameFileVersion(fileId: %q, versionId: %q, name: "Sent") { id }`, file, first), audit.VersionNamed)
	s.mutate(fmt.Sprintf(`restoreFileVersion(fileId: %q, versionId: %q) { id }`, file, first), audit.VersionRestored)
	s.mutate(fmt.Sprintf(`deleteFileVersion(fileId: %q, versionId: %q)`, file, first), audit.VersionDeleted)
	s.mutate(fmt.Sprintf(`setConfidentiality(itemId: %q, tagId: %q) { id }`, file, s.DB.ConfidentialityTag.Query().FirstIDX(ctx)), audit.ItemTagged)

	s.locks(file)
	s.officeApp(file)
	s.sharing(folder, file)
	s.trash(folder, file, copied)
	s.thin(mine)
}

func (s *server) locks(file string) {
	lock := restapi.FilesFileLockRequest{FileId: file, LockId: "one"}
	call[any](s, "POST /api/files/lock", lock, audit.FileLocked)
	call[any](s, "POST /api/files/lock", lock) // it still has it
	s.route("DELETE /api/files/lock", "/api/files/lock?lock_id=one&file_id="+file, nil, http.StatusNoContent, audit.FileUnlocked)

	// A program with a token for the file is the credential of what it does.
	made := call[restapi.FilesFileTokenResponse](s, "POST /api/files/token", restapi.FilesFileTokenRequest{FileId: file}, audit.FileTokenMade)
	id := s.all[len(s.all)-1].Details["token.id"]
	s.as(func() {
		s.bearer = s.secret(made.Token)
		s.open(file, audit.FileOpened)
		if c := s.all[len(s.all)-1].Credential; c.Type != "file_token" || c.ID != id || id == "" {
			s.t.Errorf("the token %q is the credential %+v", id, c)
		}
		s.request(http.MethodPost, "/api/files/lock", lock, http.StatusForbidden)
		s.record("a token that is only for reading", audit.ItemRefused)
		s.bearer = made.Token[:len(made.Token)-1] + "x"
		s.request(http.MethodGet, "/api/files/token", nil, http.StatusUnauthorized)
		s.record("a token that doesn't exist", audit.TokenRefused)
	})
}

func (s *server) officeApp(file string) {
	office := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, discovery, r.Host) }))
	s.t.Cleanup(office.Close)
	s.mutate(fmt.Sprintf(`createWorkspaceApp(input: {name: "Writer", protocol: WOPI, url: %q}) { id }`, office.URL), audit.AppCreated)
	data, errors := s.ask(fmt.Sprintf(`mutation { openInWorkspaceApp(fileId: %q) { token } }`, file))
	if errors != "" {
		s.t.Fatal(errors)
	}
	s.record("mutation openInWorkspaceApp", audit.FileOpenedInApp)
	s.secret(data["openInWorkspaceApp"].(map[string]any)["token"].(string))
	if line := s.all[len(s.all)-1].Line(); line != email+" opened “Budget 2027.docx” in Writer" {
		s.t.Error(line)
	}
}

func (s *server) sharing(folder, file string) {
	password := s.secret("the first of cyd")
	cyd := s.mutate(fmt.Sprintf(`createLocalUser(input: {email: "cyd@example.com", displayName: "Cyd", password: %q}) { id }`, password), audit.UserCreated)
	shared := s.mutate(`createSharedDrive(name: "Team") { id }`, audit.DriveCreated)
	share := func(role string, want ...audit.Action) string {
		return s.mutate(fmt.Sprintf(`shareItem(input: {itemId: %q, subjectType: "USER", subjectId: %q, role: %q}) { id }`, folder, cyd, role), want...)
	}
	access := func(id, level string, want ...audit.Action) {
		s.mutate(fmt.Sprintf(`setGeneralAccess(input: {itemId: %q, level: %q, role: "VIEWER"}) { level }`, id, level), want...)
	}

	s.as(func() {
		s.request(http.MethodPost, "/api/auth/login", map[string]string{"idp_id": s.DB.User.Query().Where(user.Email(email)).QueryIdp().OnlyIDX(s.t.Context()), "email": "cyd@example.com", "password": password}, http.StatusOK)
		s.record("the sign-in of somebody else", audit.SignIn)
		rename := fmt.Sprintf(`mutation { renameItem(id: %q, newName: "Mine") { id } }`, file)
		if e := s.refused(rename, audit.ItemRefused); e.Line() != "Refused: cyd@example.com tried to use “Budget 2027.docx”" || e.Details["drive.id"] == "" {
			s.t.Errorf("%s: %+v", e.Line(), e)
		}
		if _, errors := s.ask(rename); errors == "" || len(s.take()) != 0 {
			s.t.Error("refusing the same again is another event at once")
		}
		if e := s.refused(`{ adminUsers { totalCount } }`, audit.AdminRefused); e.Item.ID != "adminUsers" || e.Item.Name == "" {
			s.t.Errorf("%+v", e)
		}
		if _, errors := s.ask(`mutation { renameItem(id: "nothing", newName: "Mine") { id } }`); errors == "" || len(s.take()) != 0 {
			s.t.Error("something that doesn't exist is an event")
		}
	})

	grant := share("VIEWER", audit.ItemShared)
	if e := s.all[len(s.all)-1]; e.Line() != email+" shared “Plans” with cyd@example.com as VIEWER" || e.Details["with.id"] != cyd {
		s.t.Errorf("%s: %+v", e.Line(), e)
	}
	share("VIEWER") // as it is already
	share("FULL_EDITOR", audit.ShareChanged)
	s.mutate(fmt.Sprintf(`revokeAccess(grantId: %q)`, grant), audit.ShareRevoked)
	s.mutate(fmt.Sprintf(`setInheritance(itemId: %q, inherit: false)`, file), audit.InheritanceChanged)
	access(shared, "TENANT", audit.GeneralAccessChanged)

	// A visitor with a public link.
	access(file, "PUBLIC", audit.PublicLinkOn)
	s.as(func() {
		s.open(file, audit.FileOpened)
		if e := s.all[len(s.all)-1]; e.Line() != "A visitor opened “Budget 2027.docx”" {
			s.t.Errorf("%s: %+v", e.Line(), e)
		}
		other := s.DB.DriveItem.Query().Where(driveitem.Name("Copy.docx")).OnlyIDX(s.t.Context())
		s.request(http.MethodPost, "/api/files/downloadsession/init", restapi.FilesDownloadSessionInitRequest{Items: []restapi.FilesDownloadSelection{{Id: other}}}, http.StatusNotFound)
		s.record("a visitor without a link", audit.ItemRefused)
		s.request(http.MethodPost, storage.WebhookPath+"nothing", nil, http.StatusUnauthorized) // without a token
		s.record("nothing")
		s.bearer = s.secret("plw_made-up")
		s.request(http.MethodPost, storage.WebhookPath+"nothing", nil, http.StatusUnauthorized)
		s.record("a webhook with a wrong token", audit.TokenRefused)
	})
	access(file, "RESTRICTED", audit.PublicLinkOff)
}

func (s *server) trash(folder, file, copied string) {
	do := func(mutation string, ids []string, want ...audit.Action) {
		s.mutate(fmt.Sprintf(`%s(ids: ["%s"]) { id }`, mutation, strings.Join(ids, `", "`)), want...)
	}
	do("deleteItems", []string{file, copied}, audit.ItemTrashed, audit.ItemTrashed)
	do("restoreItems", []string{file}, audit.ItemRestored)
	do("deleteForever", []string{copied}, audit.ItemDeleted)

	// What was in the trash for too long.
	do("deleteItems", []string{folder}, audit.ItemTrashed)
	long := time.Now().UTC().Add(-s.FSOps.TrashRetention - time.Hour)
	s.DB.DriveItem.UpdateOneID(folder).SetTrashedAt(long).ExecX(db.Unguarded(s.t.Context()))
	s.system = nil
	s.mutate(`requestJob(id: "purge_expired_trash") { id }`, audit.JobRequested, audit.JobRequested)
	s.wait("job purge_expired_trash", audit.TrashExpired, audit.ItemDeleted)
}

// wait looks for what the worker does by itself.
func (s *server) wait(what string, want ...audit.Action) {
	s.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		s.record("nothing")
		var got []audit.Action
		for _, e := range s.system {
			if got = append(got, e.Action); e.TenantID == audit.Native || strings.Contains(e.Line(), "  ") || !strings.HasPrefix(e.Line(), "Platrium ") {
				s.t.Errorf("%s: %+v", e.Line(), e)
			}
		}
		if slices.Sort(got); slices.Equal(got, want) {
			s.did[what] = true
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("%s recorded %v", what, got)
		}
	}
}

func (s *server) thin(parent string) {
	ctx := db.Unguarded(s.t.Context())
	name := "Notes.txt"
	file, _ := s.save(restapi.FilesUploadEntry{ParentId: &parent, Name: &name}, "one", audit.FileCreated)
	first := s.DB.FileVersion.Query().Where(fileversion.FileID(file)).OnlyX(ctx)
	hour := time.Now().UTC().Truncate(time.Hour).Add(-5 * time.Hour)
	for i := range 3 {
		s.DB.FileVersion.Create().SetTenantID(first.TenantID).SetFileID(file).SetSize(first.Size).SetMimeType(first.MimeType).
			SetChunkCount(first.ChunkCount).SetManifest(first.Manifest).SetCreatedAt(hour.Add(time.Duration(i) * time.Minute)).ExecX(ctx)
	}
	s.DB.Drive.UpdateOneID(parent).AddVersionsUsed(3 * first.Size).ExecX(ctx)
	s.record("nothing")
	s.system = nil
	force := true
	s.save(restapi.FilesUploadEntry{FileId: &file, Force: &force}, "two", audit.FileSaved)
	s.wait("job thin_versions", audit.VersionsThinned)
}
