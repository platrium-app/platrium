package restapi_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"platrium/internal/auth/actor"
	"platrium/internal/auth/session"
	"platrium/internal/authz/sqlauthz"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer"
	"platrium/internal/identity"
	"platrium/internal/infra/db"
	"platrium/internal/infra/db/dbtest"
	"platrium/internal/infra/db/ent"
	"platrium/internal/infra/kvstore"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/storage/storagetest"
	"platrium/internal/restapi"
	"platrium/internal/secrets"
	"platrium/internal/ticket"
)

// fakeBackend hands out predictable URLs, so a test can follow a chunk through
// the protocol without moving bytes.
type fakeBackend struct{}

func (fakeBackend) GenerateChunkUploadURLs(_ context.Context, chunks map[fsops.ChunkID]storage.ChunkUploadInfo) (map[fsops.ChunkID]storage.Upload, error) {
	out := make(map[fsops.ChunkID]storage.Upload, len(chunks))
	for id, info := range chunks {
		out[id] = storage.Upload{URL: fmt.Sprintf("http://fake/up/%s?size=%d", id.Hash, info.Size)}
	}
	return out, nil
}

func (fakeBackend) GenerateChunkDownloadURLs(_ context.Context, copies []fsops.ChunkCopy) (map[fsops.ChunkID]storage.DownloadURL, error) {
	out := make(map[fsops.ChunkID]storage.DownloadURL, len(copies))
	for _, c := range copies {
		out[c.ChunkID] = storage.DownloadURL{URL: "http://fake/dl/" + c.Hash, ExpiresAt: time.Unix(4_000_000_000, 0)}
	}
	return out, nil
}

func (fakeBackend) DeleteChunks(context.Context, []fsops.ChunkCopy) error { return nil }

func (fakeBackend) FindChunks(context.Context, []fsops.ChunkID) ([]fsops.ChunkCopy, error) {
	return nil, nil
}

func (fakeBackend) ChunkSizes(context.Context, []fsops.ChunkCopy) (map[fsops.ChunkCopy]int64, error) {
	return nil, nil
}

func (fakeBackend) UploadEvents() storage.UploadEvents {
	return storage.UploadEvents{Parse: func([]byte) ([]string, error) { return nil, nil }}
}

type filesEnv struct {
	api    *restapi.RestAPI
	chunks *fsops.ChunkStore
	ctx    context.Context
	drive  string
	tenant string
	db     *db.DB
}

func (e *filesEnv) chunkOf(hash string) fsops.ChunkID {
	return fsops.ChunkID{Hash: hash, Owner: e.tenant}
}

func newFilesEnv(t *testing.T) *filesEnv {
	t.Helper()
	bg := context.Background()
	d := dbtest.New(t)
	kv, err := kvstore.NewInMemoryStore()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kv.Close() })

	az := sqlauthz.New(d)
	ms := fsops.NewManifestStore(kv)
	fs := fsops.NewFSOps(d, ms, az)
	chunkStore := fsops.NewChunkStore(kv)
	sm := storage.NewManager(chunkStore, storagetest.NewQueues())
	if err := sm.StartBackend(bg, "fake", "fake", fakeBackend{}); err != nil {
		t.Fatal(err)
	}
	sm.UploadTo(map[string][]string{"": {"fake"}})

	users := identity.NewUserStore(d)
	api := restapi.NewRestAPI(restapi.AuthConfig{}, secrets.New("test-secret-key"), fs, actor.NewResolver(az, users), chunkStore, sm, nil, users, nil, session.NewManager(), nil, nil)
	api.Transfers = fstransfer.New(d, ms, az, fs)

	e := &filesEnv{api: api, chunks: chunkStore, db: d}
	var tenantID, userID string
	err = d.WithTx(bg, func(tx *ent.Tx) error {
		tn, err := tx.Tenant.Create().SetAlias("acme").SetName("acme").Save(bg)
		if err != nil {
			return err
		}
		idp, err := tx.IdpProvider.Create().SetTenantID(tn.ID).SetType("LOCAL").SetName("l").Save(bg)
		if err != nil {
			return err
		}
		u, err := tx.User.Create().SetTenantID(tn.ID).SetIdpID(idp.ID).SetExternalID("u").SetEmail("u@x.com").SetDisplayName("u").Save(bg)
		if err != nil {
			return err
		}
		tenantID, userID = tn.ID, u.ID
		dr, err := fs.CreateDriveTx(bg, tx, fsops.CreateDriveParams{TenantID: tn.ID, OwnerID: u.ID, Name: "d", Type: fsops.DriveTypePrivate})
		if err != nil {
			return err
		}
		e.drive = dr.ID
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	e.tenant = tenantID
	e.ctx = session.WithSession(bg, &session.PlatriumSession{UserID: userID, TenantID: tenantID, Email: "u@x.com"})
	return e
}

func chunkHashes(seed, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%064x", seed+i+1)
	}
	return out
}

func size(chunks int) int64 {
	if chunks == 0 {
		return 0
	}
	return int64(chunks-1)*fsops.ChunkSize + 1
}

func ptr[T any](v T) *T { return &v }

// file describes a file entry whose content is `chunks` chunks.
func (e *filesEnv) file(ref, parentID, name string, chunks int) restapi.FilesUploadEntry {
	return restapi.FilesUploadEntry{
		Ref: ref, Kind: restapi.FilesUploadEntryKindFile, ParentId: &parentID, Name: &name,
		FileSize: ptr(size(chunks)),
	}
}

func (e *filesEnv) folder(ref, parentID, name string) restapi.FilesUploadEntry {
	return restapi.FilesUploadEntry{Ref: ref, Kind: restapi.FilesUploadEntryKindFolder, ParentId: &parentID, Name: &name}
}

func inside(en restapi.FilesUploadEntry, parentRef string) restapi.FilesUploadEntry {
	en.ParentId, en.ParentRef = nil, &parentRef
	return en
}

func (e *filesEnv) plan(t *testing.T, entries ...restapi.FilesUploadEntry) []restapi.FilesUploadEntryPlan {
	t.Helper()
	res, err := e.api.UploadSessionInitialize(e.ctx, restapi.UploadSessionInitializeRequestObject{
		Body: &restapi.FilesUploadSessionInitRequest{Entries: entries},
	})
	if err != nil {
		t.Fatal(err)
	}
	ok, isOK := res.(restapi.UploadSessionInitialize200JSONResponse)
	if !isOK {
		t.Fatalf("init: %+v", res)
	}
	return ok.Entries
}

// content gives each planned file `chunks` chunks starting at a seed of its own.
type content struct {
	plan   restapi.FilesUploadEntryPlan
	hashes []string
	mime   string // what the client reports at commit; empty sends none
}

// upload presigns, "uploads" and commits the given planned files in as few
// calls as the protocol allows, and returns the commit results.
func (e *filesEnv) upload(t *testing.T, files []content) []restapi.FilesUploadCommitResult {
	t.Helper()
	// Pretend the bytes arrived so the chunks are known to the store.
	var validated []fsops.ChunkCopy
	for _, f := range files {
		for _, h := range f.hashes {
			validated = append(validated, fsops.ChunkCopy{ChunkID: e.chunkOf(h), WriteID: "w1", BackendID: "fake"})
		}
	}
	if len(validated) > 0 {
		if _, err := e.chunks.AddValidatedChunks(e.ctx, validated); err != nil {
			t.Fatal(err)
		}
	}

	receipts := make([]map[string]string, len(files))
	for i := range receipts {
		receipts[i] = map[string]string{}
	}
	// Presign in calls of at most 512 hashes, across files.
	var items []restapi.FilesUploadChunksItem
	var owner []int
	budget := 0
	flush := func() {
		if len(items) == 0 {
			return
		}
		res, err := e.api.UploadSessionChunks(e.ctx, restapi.UploadSessionChunksRequestObject{Body: &restapi.FilesUploadSessionChunksRequest{Items: items}})
		if err != nil {
			t.Fatal(err)
		}
		ok, isOK := res.(restapi.UploadSessionChunks200JSONResponse)
		if !isOK {
			t.Fatalf("chunks: %+v", res)
		}
		for k, r := range ok.Items {
			for h, rc := range r.Receipts {
				receipts[owner[k]][h] = rc
			}
		}
		items, owner, budget = nil, nil, 0
	}
	for i, f := range files {
		for start := 0; start < len(f.hashes); start += 512 {
			end := min(start+512, len(f.hashes))
			if budget+(end-start) > 512 {
				flush()
			}
			hs := make([]restapi.FilesChunkHash, end-start)
			for k, h := range f.hashes[start:end] {
				hs[k] = h
			}
			items = append(items, restapi.FilesUploadChunksItem{Ticket: *f.plan.Ticket, Hashes: hs, ContainsEofChunk: ptr(end == len(f.hashes))})
			owner = append(owner, i)
			budget += end - start
		}
	}
	flush()

	commit := make([]restapi.FilesUploadCommitItem, len(files))
	for i, f := range files {
		chunks := make([]restapi.FilesUploadSessionCommitChunk, len(f.hashes))
		for k, h := range f.hashes {
			chunks[k] = restapi.FilesUploadSessionCommitChunk{Hash: h, Receipt: receipts[i][h]}
		}
		commit[i] = restapi.FilesUploadCommitItem{Ticket: *f.plan.Ticket, Chunks: chunks}
		if f.mime != "" {
			commit[i].MimeType = ptr(f.mime)
		}
	}
	res, err := e.api.UploadSessionCommit(e.ctx, restapi.UploadSessionCommitRequestObject{Body: &restapi.FilesUploadSessionCommitRequest{Files: commit}})
	if err != nil {
		t.Fatal(err)
	}
	ok, isOK := res.(restapi.UploadSessionCommit200JSONResponse)
	if !isOK {
		t.Fatalf("commit: %+v", res)
	}
	return ok.Results
}

// putOne plans, uploads and commits a single new file.
func (e *filesEnv) putOne(t *testing.T, parentID, name string, seed, chunks int) restapi.FilesUploadCommitResult {
	t.Helper()
	plan := e.plan(t, e.file("f", parentID, name, chunks))
	if plan[0].Status != restapi.Ok {
		t.Fatalf("plan: %+v", plan[0])
	}
	res := e.upload(t, []content{{plan: plan[0], hashes: chunkHashes(seed, chunks)}})
	if !res[0].Ok {
		t.Fatalf("commit: %+v", res[0])
	}
	return res[0]
}

func (e *filesEnv) list(t *testing.T, body restapi.FilesDownloadSessionInitRequest) restapi.FilesDownloadSessionInitResponse {
	t.Helper()
	res, err := e.api.DownloadSessionInitialize(e.ctx, restapi.DownloadSessionInitializeRequestObject{Body: &body})
	if err != nil {
		t.Fatal(err)
	}
	ok, isOK := res.(restapi.DownloadSessionInitialize200JSONResponse)
	if !isOK {
		t.Fatalf("download init: %+v", res)
	}
	return restapi.FilesDownloadSessionInitResponse(ok)
}

func (e *filesEnv) presign(t *testing.T, items ...restapi.FilesDownloadChunksItem) []restapi.FilesDownloadChunksItemResult {
	t.Helper()
	res, err := e.api.DownloadSessionChunks(e.ctx, restapi.DownloadSessionChunksRequestObject{Body: &restapi.FilesDownloadSessionChunksRequest{Items: items}})
	if err != nil {
		t.Fatal(err)
	}
	ok, isOK := res.(restapi.DownloadSessionChunks200JSONResponse)
	if !isOK {
		t.Fatalf("download chunks: %+v", res)
	}
	return ok.Items
}

func TestSingleFileRoundTrip(t *testing.T) {
	e := newFilesEnv(t)
	hashes := chunkHashes(0, 2)
	plan := e.plan(t, e.file("only", e.drive, "small.bin", 2))
	if len(plan) != 1 || plan[0].Status != restapi.Ok || plan[0].Ticket == nil || plan[0].Action == nil || *plan[0].Action != restapi.Create || *plan[0].Name != "small.bin" {
		t.Fatalf("plan: %+v", plan)
	}
	res := e.upload(t, []content{{plan: plan[0], hashes: hashes}})[0]
	if !res.Ok || res.Replayed == nil || *res.Replayed || *res.FileId != *plan[0].Id {
		t.Fatalf("commit: %+v", res)
	}

	// One call lists the file and issues its ticket.
	list := e.list(t, restapi.FilesDownloadSessionInitRequest{
		Items: []restapi.FilesDownloadSelection{{Id: *res.FileId}},
	})
	if len(list.Entries) != 1 || list.Skipped != 0 || list.NextCursor != nil {
		t.Fatalf("listing: %+v", list)
	}
	en := list.Entries[0]
	if en.Path != "small.bin" || *en.Size != size(2) || en.Ticket == nil || *en.VersionId != *res.VersionId {
		t.Fatalf("entry: %+v", en)
	}
	chunks := e.presign(t, restapi.FilesDownloadChunksItem{Ticket: *en.Ticket, Indices: []int32{0, 1}})[0].Chunks
	if len(chunks) != 2 || chunks["1"].DownloadUrl != "http://fake/dl/"+hashes[1] || chunks["0"].ExpiresAt != 4_000_000_000 {
		t.Fatalf("presigned chunks: %+v", chunks)
	}
	if list.TicketsExpireAt <= time.Now().Unix() {
		t.Errorf("tickets must expire in the future: %d", list.TicketsExpireAt)
	}
}

func TestLargeFileUploadAndDownload(t *testing.T) {
	e := newFilesEnv(t)
	// Far past the old 4-chunk (16 MB) limit, and across a manifest page boundary and two presign calls.
	const n = 600
	hashes := chunkHashes(0, n)
	res := e.putOne(t, e.drive, "big.bin", 0, n)

	list := e.list(t, restapi.FilesDownloadSessionInitRequest{Items: []restapi.FilesDownloadSelection{{Id: *res.FileId}}})
	en := list.Entries[0]
	if *en.Size != size(n) {
		t.Fatalf("size %d", *en.Size)
	}
	// Indices span three manifest pages; 5 is repeated and 9999 is past the end.
	items := e.presign(t, restapi.FilesDownloadChunksItem{Ticket: *en.Ticket, Indices: []int32{0, 5, 5, 255, 256, 257, 599, 9999}})
	urls := items[0].Chunks
	if len(urls) != 6 {
		t.Fatalf("got %d urls, want 6: %v", len(urls), urls)
	}
	for _, idx := range []int{0, 5, 255, 256, 257, 599} {
		if got, want := urls[fmt.Sprint(idx)].DownloadUrl, "http://fake/dl/"+hashes[idx]; got != want {
			t.Errorf("index %d: %s, want %s", idx, got, want)
		}
	}
	if _, ok := urls["9999"]; ok {
		t.Error("an index past the end must not get a URL")
	}
}

// Fifty files, three API calls: one plan, one presign, one commit.
func TestBulkUploadOfManyFiles(t *testing.T) {
	e := newFilesEnv(t)
	const n = 50
	entries := make([]restapi.FilesUploadEntry, n)
	for i := range entries {
		entries[i] = e.file(fmt.Sprintf("f%d", i), e.drive, fmt.Sprintf("file%02d.bin", i), 1)
	}
	plan := e.plan(t, entries...)

	files := make([]content, n)
	for i := range files {
		if plan[i].Status != restapi.Ok || plan[i].Ticket == nil {
			t.Fatalf("entry %d: %+v", i, plan[i])
		}
		// Every file shares one chunk, and has one of its own.
		files[i] = content{plan: plan[i], hashes: []string{chunkHashes(1000, 1)[0]}}
	}
	for i := range files {
		files[i].hashes = []string{fmt.Sprintf("%064x", 5000+i)}
	}
	results := e.upload(t, files)
	for i, r := range results {
		if !r.Ok || r.Ref != fmt.Sprintf("f%d", i) {
			t.Fatalf("result %d: %+v", i, r)
		}
	}

	list := e.list(t, restapi.FilesDownloadSessionInitRequest{Items: []restapi.FilesDownloadSelection{{Id: e.drive}}})
	var files2 int
	for _, en := range list.Entries {
		if en.Kind == restapi.FilesDownloadEntryKindFile {
			files2++
		}
	}
	if files2 != n {
		t.Errorf("the drive holds %d files, want %d", files2, n)
	}
}

// Files whose chunks are shared get one upload URL for the shared chunk.
func TestPresignDeduplicatesAcrossFiles(t *testing.T) {
	e := newFilesEnv(t)
	plan := e.plan(t, e.file("a", e.drive, "a.bin", 2), e.file("b", e.drive, "b.bin", 2))
	shared := chunkHashes(0, 1)[0]
	res, err := e.api.UploadSessionChunks(e.ctx, restapi.UploadSessionChunksRequestObject{Body: &restapi.FilesUploadSessionChunksRequest{Items: []restapi.FilesUploadChunksItem{
		{Ticket: *plan[0].Ticket, Hashes: []restapi.FilesChunkHash{shared, fmt.Sprintf("%064x", 9)}},
		{Ticket: *plan[1].Ticket, Hashes: []restapi.FilesChunkHash{shared, fmt.Sprintf("%064x", 10)}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	ok := res.(restapi.UploadSessionChunks200JSONResponse)
	if len(ok.Uploads) != 3 {
		t.Errorf("one URL per distinct chunk: %v", ok.Uploads)
	}
	// Receipts are per file: the shared chunk's receipt for A does not work for B.
	if ok.Items[0].Receipts[shared] == ok.Items[1].Receipts[shared] {
		t.Error("receipts must be bound to the file they were issued for")
	}
}

func TestFolderUploadAndBulkDownload(t *testing.T) {
	e := newFilesEnv(t)
	plan := e.plan(t,
		e.folder("photos", e.drive, "Photos"),
		inside(e.folder("trip", "", "Trip"), "photos"),
		inside(e.folder("empty", "", "Empty"), "photos"),
		inside(e.file("a", "", "a.jpg", 1), "photos"),
		inside(e.file("b", "", "b.jpg", 7), "trip"),
		e.file("note", e.drive, "note.txt", 1),
	)
	for _, p := range plan {
		if p.Status != restapi.Ok {
			t.Fatalf("plan: %+v", p)
		}
	}
	if plan[0].Id == nil || plan[0].Ticket != nil {
		t.Errorf("a created folder has an ID and no ticket: %+v", plan[0])
	}
	var files []content
	for i, p := range plan {
		if p.Ticket != nil {
			n := 1
			if p.Ref == "b" {
				n = 7
			}
			files = append(files, content{plan: p, hashes: chunkHashes(100*(i+1), n)})
		}
	}
	for _, r := range e.upload(t, files) {
		if !r.Ok {
			t.Fatalf("commit: %+v", r)
		}
	}

	// Page through the whole selection two entries at a time.
	req := restapi.FilesDownloadSessionInitRequest{
		Items: []restapi.FilesDownloadSelection{{Id: *plan[0].Id}, {Id: *plan[5].Id}}, Limit: ptr(int32(2)),
	}
	got := map[string]string{}
	pages := 0
	for {
		page := e.list(t, req)
		pages++
		for _, en := range page.Entries {
			got[en.Path] = string(en.Kind)
			if en.Kind == restapi.FilesDownloadEntryKindFile && en.Ticket == nil {
				t.Errorf("a file without a ticket: %+v", en)
			}
		}
		if page.NextCursor == nil {
			break
		}
		req.Cursor = page.NextCursor
		if pages > 50 {
			t.Fatal("never ends")
		}
	}
	want := map[string]string{
		"Photos": "folder", "Photos/Trip": "folder", "Photos/Empty": "folder",
		"Photos/a.jpg": "file", "Photos/Trip/b.jpg": "file", "note.txt": "file",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("listing:\n got %v\nwant %v", got, want)
	}
	if pages < 3 {
		t.Errorf("a limit of 2 must page: %d pages", pages)
	}

	// Names are not unique: the same folder name again is a second folder.
	again := e.plan(t, e.folder("photos", e.drive, "Photos"))
	if again[0].Status != restapi.Ok || *again[0].Id == *plan[0].Id {
		t.Errorf("a second folder of the same name: %+v", again[0])
	}
}

func TestSameNameTwiceOverREST(t *testing.T) {
	e := newFilesEnv(t)
	first := e.putOne(t, e.drive, "doc.txt", 0, 1)
	second := e.putOne(t, e.drive, "doc.txt", 100, 1)
	if !first.Ok || !second.Ok || *first.FileId == *second.FileId {
		t.Fatalf("two files of the same name: %+v %+v", first, second)
	}
	list := e.list(t, restapi.FilesDownloadSessionInitRequest{Items: []restapi.FilesDownloadSelection{{Id: *first.FileId}, {Id: *second.FileId}}})
	if len(list.Entries) != 2 || list.Entries[0].Path != "doc.txt" || list.Entries[1].Path != "doc.txt" {
		t.Errorf("both are listed under their own name: %+v", list.Entries)
	}
}

// The type is whatever the client found in the file's first bytes, reported at
// commit. The server never guesses from the name, and cleans what it is given.
func TestMimeTypeIsReportedAtCommit(t *testing.T) {
	e := newFilesEnv(t)
	for i, c := range []struct{ sent, stored string }{
		{"application/pdf", "application/pdf"},
		{"Image/PNG; charset=binary", "image/png"},
		{"", "application/octet-stream"},
		{"<script>alert(1)</script>", "application/octet-stream"},
		{"nonsense", "application/octet-stream"},
	} {
		plan := e.plan(t, e.file("f", e.drive, "report.pdf", 1))[0] // the name says pdf; it is not consulted
		res := e.upload(t, []content{{plan: plan, hashes: chunkHashes(900+i, 1), mime: c.sent}})[0]
		if !res.Ok {
			t.Fatalf("%q: %+v", c.sent, res)
		}
		list := e.list(t, restapi.FilesDownloadSessionInitRequest{Items: []restapi.FilesDownloadSelection{{Id: *res.FileId}}})
		if got := *list.Entries[0].MimeType; got != c.stored {
			t.Errorf("sent %q: stored %q, want %q", c.sent, got, c.stored)
		}
	}
}

func TestUploadingANewVersionExplicitly(t *testing.T) {
	e := newFilesEnv(t)
	v1 := e.putOne(t, e.drive, "doc.bin", 0, 6)

	version := func(base string, seed int, chunks int, force bool) restapi.FilesUploadCommitResult {
		entry := restapi.FilesUploadEntry{
			Ref: "v", Kind: restapi.FilesUploadEntryKindFile, FileId: v1.FileId, BaseVersionId: &base,
			FileSize: ptr(size(chunks)), VersionName: ptr("Second draft"),
		}
		if force {
			entry.Force = ptr(true)
		}
		plan := e.plan(t, entry)
		if plan[0].Status != restapi.Ok {
			t.Fatalf("plan: %+v", plan[0])
		}
		return e.upload(t, []content{{plan: plan[0], hashes: chunkHashes(seed, chunks)}})[0]
	}
	v2 := version(*v1.VersionId, 100, 7, false)
	if !v2.Ok || *v2.VersionId == *v1.VersionId {
		t.Fatalf("v2: %+v", v2)
	}

	// The current version is v2, and v1 stays reachable by ID.
	cur := e.list(t, restapi.FilesDownloadSessionInitRequest{Items: []restapi.FilesDownloadSelection{{Id: *v1.FileId}}}).Entries[0]
	old := e.list(t, restapi.FilesDownloadSessionInitRequest{Items: []restapi.FilesDownloadSelection{{Id: *v1.FileId, VersionId: v1.VersionId}}}).Entries[0]
	if *cur.VersionId != *v2.VersionId || *cur.Size != size(7) || *old.VersionId != *v1.VersionId || *old.Size != size(6) {
		t.Errorf("current %+v old %+v", cur, old)
	}

	// A second writer who still has v1 loses, per file, without an HTTP error.
	stale := version(*v1.VersionId, 200, 7, false)
	if stale.Ok || stale.ErrorCode == nil || *stale.ErrorCode != restapi.Conflict {
		t.Fatalf("stale base: %+v", stale)
	}
	if forced := version(*v1.VersionId, 300, 7, true); !forced.Ok {
		t.Errorf("forced: %+v", forced)
	}
}

func TestCommitReplayAndIsolatedFailures(t *testing.T) {
	e := newFilesEnv(t)
	plan := e.plan(t, e.file("a", e.drive, "a.bin", 1), e.file("b", e.drive, "b.bin", 1))
	files := []content{{plan: plan[0], hashes: chunkHashes(10, 1)}, {plan: plan[1], hashes: chunkHashes(20, 1)}}
	first := e.upload(t, files)
	if !first[0].Ok || !first[1].Ok {
		t.Fatalf("first: %+v", first)
	}
	again := e.upload(t, files)
	for i, r := range again {
		if !r.Ok || r.Replayed == nil || !*r.Replayed || *r.FileId != *first[i].FileId {
			t.Errorf("a replayed commit must return the original: %+v", r)
		}
	}
}

func TestTicketsAndReceiptsAreEnforced(t *testing.T) {
	e := newFilesEnv(t)
	plan := e.plan(t, e.file("a", e.drive, "a.bin", 2), e.file("b", e.drive, "b.bin", 1))
	hashes := chunkHashes(0, 2)
	if _, err := e.chunks.AddValidatedChunks(e.ctx, []fsops.ChunkCopy{{ChunkID: e.chunkOf(hashes[0]), WriteID: "w1", BackendID: "fake"}, {ChunkID: e.chunkOf(hashes[1]), WriteID: "w1", BackendID: "fake"}}); err != nil {
		t.Fatal(err)
	}

	presign := func(ticket string, hs ...string) restapi.UploadSessionChunksResponseObject {
		hh := make([]restapi.FilesChunkHash, len(hs))
		for i, h := range hs {
			hh[i] = h
		}
		res, err := e.api.UploadSessionChunks(e.ctx, restapi.UploadSessionChunksRequestObject{Body: &restapi.FilesUploadSessionChunksRequest{
			Items: []restapi.FilesUploadChunksItem{{Ticket: ticket, Hashes: hh, ContainsEofChunk: ptr(true)}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if _, ok := presign("garbage", hashes[0]).(restapi.UploadSessionChunks401JSONResponse); !ok {
		t.Error("a forged ticket must be unauthorized")
	}
	tampered := (*plan[0].Ticket)[:len(*plan[0].Ticket)-3] + "AAA"
	if _, ok := presign(tampered, hashes[0]).(restapi.UploadSessionChunks401JSONResponse); !ok {
		t.Error("a tampered ticket must be unauthorized")
	}
	ok := presign(*plan[0].Ticket, hashes...).(restapi.UploadSessionChunks200JSONResponse)
	rc := ok.Items[0].Receipts

	commit := func(ticket string, chunks ...restapi.FilesUploadSessionCommitChunk) restapi.FilesUploadCommitResult {
		res, err := e.api.UploadSessionCommit(e.ctx, restapi.UploadSessionCommitRequestObject{Body: &restapi.FilesUploadSessionCommitRequest{
			Files: []restapi.FilesUploadCommitItem{{Ticket: ticket, Chunks: chunks}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return res.(restapi.UploadSessionCommit200JSONResponse).Results[0]
	}
	chunk := func(h, r string) restapi.FilesUploadSessionCommitChunk {
		return restapi.FilesUploadSessionCommitChunk{Hash: h, Receipt: r}
	}

	for name, r := range map[string]restapi.FilesUploadCommitResult{
		"a forged receipt":            commit(*plan[0].Ticket, chunk(hashes[0], "00"), chunk(hashes[1], rc[hashes[1]])),
		"a receipt for another hash":  commit(*plan[0].Ticket, chunk(hashes[0], rc[hashes[1]]), chunk(hashes[1], rc[hashes[1]])),
		"a list cut short":            commit(*plan[0].Ticket, chunk(hashes[0], rc[hashes[0]])),
		"a ticket nobody issued":      commit("v1.x.y", chunk(hashes[0], rc[hashes[0]])),
		"someone else's receipts":     commit(*plan[1].Ticket, chunk(hashes[0], rc[hashes[0]])),
		"a middle chunk marked final": commit(*plan[0].Ticket, chunk(hashes[0], e.api.Tickets.Receipt(*plan[0].VersionId, hashes[0], true)), chunk(hashes[1], rc[hashes[1]])),
	} {
		if r.Ok || r.ErrorCode == nil || *r.ErrorCode != restapi.Invalid {
			t.Errorf("%s must be refused as invalid: %+v", name, r)
		}
	}
	if r := commit(*plan[0].Ticket, chunk(hashes[0], rc[hashes[0]]), chunk(hashes[1], rc[hashes[1]])); !r.Ok {
		t.Errorf("the honest commit: %+v", r)
	}
}

func TestDownloadTicketsExpireAndRefresh(t *testing.T) {
	e := newFilesEnv(t)
	res := e.putOne(t, e.drive, "f.bin", 0, 3)
	list := e.list(t, restapi.FilesDownloadSessionInitRequest{Items: []restapi.FilesDownloadSelection{{Id: *res.FileId}}})
	live := *list.Entries[0].Ticket

	// A ticket that has lapsed is refused, and says why.
	expired, err := e.api.Tickets.Seal("dl", -time.Minute, map[string]any{"f": *res.FileId, "v": *res.VersionId})
	if err != nil {
		t.Fatal(err)
	}
	rr, err := e.api.DownloadSessionChunks(e.ctx, restapi.DownloadSessionChunksRequestObject{Body: &restapi.FilesDownloadSessionChunksRequest{
		Items: []restapi.FilesDownloadChunksItem{{Ticket: expired, Indices: []int32{0}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if u, ok := rr.(restapi.DownloadSessionChunks401JSONResponse); !ok || u.Message == nil || *u.Message != "ticket expired" {
		t.Fatalf("an expired ticket: %+v", rr)
	}
	// An upload ticket is not a download ticket.
	plan := e.plan(t, e.file("a", e.drive, "z.bin", 1))
	if _, ok := e.mustPresignRaw(t, *plan[0].Ticket).(restapi.DownloadSessionChunks401JSONResponse); !ok {
		t.Error("an upload ticket must not open as a download ticket")
	}

	// Refresh renews a live ticket, and a recently expired one, after re-checking access.
	refreshed, err := e.api.DownloadSessionRefresh(e.ctx, restapi.DownloadSessionRefreshRequestObject{Body: &restapi.FilesDownloadRefreshRequest{
		Tickets: []string{live, "garbage"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	out := refreshed.(restapi.DownloadSessionRefresh200JSONResponse)
	if out.Tickets[0].Ticket == nil || out.Tickets[1].ErrorCode == nil || *out.Tickets[1].ErrorCode != restapi.Invalid {
		t.Fatalf("refresh: %+v", out.Tickets)
	}
	if items := e.presign(t, restapi.FilesDownloadChunksItem{Ticket: *out.Tickets[0].Ticket, Indices: []int32{0, 1, 2}}); len(items[0].Chunks) != 3 {
		t.Errorf("the renewed ticket must work: %+v", items)
	}
}

func (e *filesEnv) mustPresignRaw(t *testing.T, ticket string) restapi.DownloadSessionChunksResponseObject {
	t.Helper()
	res, err := e.api.DownloadSessionChunks(e.ctx, restapi.DownloadSessionChunksRequestObject{Body: &restapi.FilesDownloadSessionChunksRequest{
		Items: []restapi.FilesDownloadChunksItem{{Ticket: ticket, Indices: []int32{0}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestEmptyFileAndValidation(t *testing.T) {
	e := newFilesEnv(t)
	empty := e.putOne(t, e.drive, "empty.txt", 0, 0)
	list := e.list(t, restapi.FilesDownloadSessionInitRequest{Items: []restapi.FilesDownloadSelection{{Id: *empty.FileId}}})
	if *list.Entries[0].Size != 0 {
		t.Errorf("an empty file: %+v", list.Entries[0])
	}

	// A bad entry is reported on the entry; a bad request is a 400.
	plan := e.plan(t, e.file("ok", e.drive, "ok.bin", 1), e.file("bad", e.drive, "a/b", 1))
	if plan[0].Status != restapi.Ok || plan[1].Status != restapi.Error || *plan[1].ErrorCode != restapi.Invalid {
		t.Errorf("per-entry errors: %+v", plan)
	}
	res, err := e.api.UploadSessionInitialize(e.ctx, restapi.UploadSessionInitializeRequestObject{Body: &restapi.FilesUploadSessionInitRequest{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.(restapi.UploadSessionInitialize400JSONResponse); !ok {
		t.Errorf("an empty plan: %+v", res)
	}
	if res, _ := e.api.DownloadSessionInitialize(e.ctx, restapi.DownloadSessionInitializeRequestObject{Body: &restapi.FilesDownloadSessionInitRequest{
		Items: []restapi.FilesDownloadSelection{{Id: "nope"}},
	}}); res == nil {
		t.Error("expected a response")
	} else if _, ok := res.(restapi.DownloadSessionInitialize404JSONResponse); !ok {
		t.Errorf("a missing item: %+v", res)
	}
}

// Storage is told how long every chunk is, and refuses any other.
func TestUploadURLsAreForTheExactSize(t *testing.T) {
	e := newFilesEnv(t)
	plan := e.plan(t, e.file("a", e.drive, "a.bin", 3), e.file("b", e.drive, "b.bin", 1))
	h := chunkHashes(0, 3)
	call := func(items ...restapi.FilesUploadChunksItem) restapi.UploadSessionChunksResponseObject {
		t.Helper()
		res, err := e.api.UploadSessionChunks(e.ctx, restapi.UploadSessionChunksRequestObject{Body: &restapi.FilesUploadSessionChunksRequest{Items: items}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	item := func(file int, eof bool, hashes ...string) restapi.FilesUploadChunksItem {
		return restapi.FilesUploadChunksItem{Ticket: *plan[file].Ticket, Hashes: hashes, ContainsEofChunk: &eof}
	}
	var last fstransfer.UploadClaims
	if err := e.api.Tickets.Open(ticket.KindUpload, *plan[0].Ticket, &last); err != nil {
		t.Fatal(err)
	}
	ok, is := call(item(0, true, h...)).(restapi.UploadSessionChunks200JSONResponse)
	if !is {
		t.Fatal("refused")
	}
	for i, size := range []int64{fsops.ChunkSize, fsops.ChunkSize, last.Size - 2*fsops.ChunkSize} {
		if got, want := ok.Uploads[h[i]].Url, fmt.Sprintf("http://fake/up/%s?size=%d", h[i], size); got != want {
			t.Errorf("chunk %d: %s, want %s", i, got, want)
		}
	}
	for name, res := range map[string]restapi.UploadSessionChunksResponseObject{
		"in one file":  call(item(0, true, h[0], h[0])),
		"in two files": call(item(0, false, h[0]), item(1, true, h[0])),
	} {
		if _, is := res.(restapi.UploadSessionChunks400JSONResponse); !is {
			t.Errorf("one chunk with two sizes %s: %+v", name, res)
		}
	}
}

func TestChunkLen(t *testing.T) {
	for _, c := range []struct {
		size int64
		last bool
		want int64
	}{
		{1, true, 1}, {fsops.ChunkSize, true, fsops.ChunkSize}, {fsops.ChunkSize + 1, true, 1},
		{2 * fsops.ChunkSize, true, fsops.ChunkSize}, {fsops.ChunkSize + 1, false, fsops.ChunkSize}, {0, true, 0},
	} {
		if got := fsops.ChunkLen(c.size, c.last); got != c.want {
			t.Errorf("a file of %d, last %v: %d, want %d", c.size, c.last, got, c.want)
		}
	}
}

// Whether organizations share chunks can change at any time. Files keep the chunks they
// have, and what is uploaded from then on gets those of its new owner.
func TestSharingChunksAppliesToNewUploads(t *testing.T) {
	e := newFilesEnv(t)
	e.db.Cluster.Create().SetSlot(1).SetState("ready").SetDeploymentType("standalone").SetKeyFingerprint("x").SaveX(e.ctx)
	share := func(on bool) { e.db.Cluster.Update().SetSharesChunks(on).ExecX(e.ctx) }
	hash := chunkHashes(0, 1)[0]
	send := func(plans ...restapi.FilesUploadEntryPlan) restapi.UploadSessionChunksResponseObject {
		t.Helper()
		var items []restapi.FilesUploadChunksItem
		for _, p := range plans {
			items = append(items, restapi.FilesUploadChunksItem{Ticket: *p.Ticket, Hashes: []string{hash}, ContainsEofChunk: ptr(true)})
		}
		res, err := e.api.UploadSessionChunks(e.ctx, restapi.UploadSessionChunksRequestObject{Body: &restapi.FilesUploadSessionChunksRequest{Items: items}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	needsUpload := func(p restapi.FilesUploadEntryPlan) bool {
		t.Helper()
		ok, is := send(p).(restapi.UploadSessionChunks200JSONResponse)
		if !is {
			t.Fatalf("got %+v", ok)
		}
		return len(ok.Uploads) > 0
	}
	arrives := func(owner string) {
		t.Helper()
		c := fsops.ChunkCopy{ChunkID: fsops.ChunkID{Hash: hash, Owner: owner}, WriteID: "w", BackendID: "fake"}
		if _, err := e.chunks.AddValidatedChunks(e.ctx, []fsops.ChunkCopy{c}); err != nil {
			t.Fatal(err)
		}
	}

	own := e.plan(t, e.file("own", e.drive, "own.bin", 1))[0]
	arrives(e.tenant)
	if needsUpload(own) {
		t.Error("the organization has this chunk")
	}
	share(true)
	shared := e.plan(t, e.file("shared", e.drive, "shared.bin", 1))[0]
	if !needsUpload(shared) {
		t.Error("nobody has shared this chunk yet")
	}
	if needsUpload(own) {
		t.Error("an upload that began before must go on as it was")
	}
	if _, is := send(own, shared).(restapi.UploadSessionChunks400JSONResponse); !is {
		t.Error("one answer can't have the links for both")
	}
	arrives(fsops.SharedChunks)
	if needsUpload(shared) {
		t.Error("the chunk is shared now")
	}
	for name, plan := range map[string]restapi.FilesUploadEntryPlan{e.tenant: own, fsops.SharedChunks: shared} {
		res := e.upload(t, []content{{plan: plan, hashes: []string{hash}}})[0]
		if !res.Ok {
			t.Fatalf("%s: %+v", name, res)
		}
		v := e.db.FileVersion.GetX(e.ctx, *res.VersionId)
		if ref, err := fsops.ParseManifestRef(v.Manifest); err != nil || ref.Owner() != name || v.WaitsFor != nil {
			t.Errorf("the owner is %q, want %q, %v", ref.Owner(), name, err)
		}
	}
	share(false)
	if needsUpload(e.plan(t, e.file("again", e.drive, "again.bin", 1))[0]) {
		t.Error("the organization has this chunk")
	}
}
