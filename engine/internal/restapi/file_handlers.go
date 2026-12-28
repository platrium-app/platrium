package restapi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"mime"
	"slices"
	"strconv"
	"strings"
	"time"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/auth/actor"
	"platrium/internal/authz"
	"platrium/internal/fsops"
	"platrium/internal/fstransfer"
	"platrium/internal/infra/storage"
	"platrium/internal/infra/telemetry"
	"platrium/internal/ticket"
)

// How long each kind of ticket lives.
//
// An upload ticket only has to outlast the upload, and the commit re-checks the
// uploader's access anyway, so it can be long. A download ticket is the access
// itself: it is short, so that removing someone's access takes effect soon, and
// a transfer that runs longer renews it through /refresh.
const (
	uploadTicketTTL   = 24 * time.Hour
	downloadTicketTTL = 30 * time.Minute
	// refreshGrace is how long after expiry a ticket may still be renewed. Renewal
	// checks access from scratch, so an old ticket only names what to renew.
	refreshGrace = 24 * time.Hour

	// maxChunksPerCall caps the chunks presigned in one request.
	maxChunksPerCall = 512
)

// downloadClaims is what a download ticket says: this tenant may read this
// version of this file, whose chunks are listed by this manifest.
type downloadClaims struct {
	TenantID  string `json:"t"`
	FileID    string `json:"f"`
	VersionID string `json:"v"`
	Manifest  []byte `json:"m"`
	Size      int64  `json:"s"`
	MimeType  string `json:"y"`
}

func claimsFor(f *fsops.File) downloadClaims {
	return downloadClaims{
		TenantID: f.TenantID, FileID: f.ID, VersionID: f.VersionID,
		Manifest: f.Manifest.Bytes(), Size: f.Size, MimeType: f.MimeType,
	}
}

// cleanMimeType returns the media type the client reported, or
// application/octet-stream when it is missing or malformed. The server does not
// guess from the file name.
func cleanMimeType(v string) string {
	if v == "" || len(v) > 255 {
		return "application/octet-stream"
	}
	mt, _, err := mime.ParseMediaType(v)
	if err != nil || !strings.Contains(mt, "/") {
		return "application/octet-stream"
	}
	return mt
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func ptr[T any](v T) *T { return &v }

// entryError describes a failure of one entry of a batch.
func entryError(err error) (FilesEntryErrorCode, string) {
	switch {
	case errors.Is(err, apperr.ErrNotFound):
		return NotFound, err.Error()
	case errors.Is(err, apperr.ErrForbidden):
		return Forbidden, err.Error()
	case errors.Is(err, apperr.ErrConflict):
		return Conflict, err.Error()
	case errors.Is(err, apperr.ErrStorageFull):
		return StorageFull, err.Error()
	case errors.Is(err, apperr.ErrInvalid):
		return Invalid, err.Error()
	}
	return Internal, "internal error"
}

// UploadSessionInitialize handles POST /files/uploadsession/init: plan a batch.
func (api *RestAPI) UploadSessionInitialize(ctx context.Context, request UploadSessionInitializeRequestObject) (UploadSessionInitializeResponseObject, error) {
	if request.Body == nil {
		return UploadSessionInitialize400JSONResponse{Message: ptr("missing request body")}, nil
	}
	body := request.Body
	var principal authz.Principal
	if g, ok := fileGrantFrom(ctx); ok {
		// Only a new version of the token's file.
		refused := UploadSessionInitialize200JSONResponse{Entries: []FilesUploadEntryPlan{}}
		for _, e := range body.Entries {
			code, msg, why := NotFound, "the token is for another file", errOtherFile
			if len(body.Entries) == 1 && e.Kind == FilesUploadEntryKindFile && deref(e.FileId) == g.FileID {
				if g.MayWrite {
					continue
				}
				code, msg, why = Forbidden, "the token is only for reading", errReadOnly
			}
			api.FSOps.Refused(ctx, cmp.Or(deref(e.FileId), deref(e.ParentId)), why)
			refused.Entries = append(refused.Entries, FilesUploadEntryPlan{Ref: e.Ref, Kind: e.Kind, Status: Error, ErrorCode: &code, Error: &msg})
		}
		if len(refused.Entries) > 0 {
			return refused, nil
		}
		principal = g.principal
	} else {
		var err error
		if principal, err = api.Actors.Principal(ctx); err != nil {
			if errors.Is(err, actor.ErrUnauthenticated) {
				return UploadSessionInitialize401JSONResponse{Message: ptr("sign in to upload")}, nil
			}
			return nil, err
		}
	}

	entries := make([]fstransfer.PlanEntry, len(body.Entries))
	for i, e := range body.Entries {
		entries[i] = fstransfer.PlanEntry{
			Ref: e.Ref, Kind: fstransfer.EntryKind(e.Kind),
			ParentID: deref(e.ParentId), ParentRef: deref(e.ParentRef), Name: deref(e.Name),
			Size:   deref(e.FileSize),
			FileID: deref(e.FileId), BaseVersionID: deref(e.BaseVersionId), Force: deref(e.Force), LockID: deref(e.LockId),
			VersionName: deref(e.VersionName),
		}
	}
	planned, err := api.Transfers.PlanUploads(ctx, fstransfer.PlanParams{
		Actor: principal, Entries: entries,
	})
	if err != nil {
		if errors.Is(err, apperr.ErrInvalid) {
			return UploadSessionInitialize400JSONResponse{Message: ptr(err.Error())}, nil
		}
		return nil, err
	}

	// Said here, before the client has read a single byte.
	var noStorage error
	if i := slices.IndexFunc(planned, func(pe *fstransfer.PlannedEntry) bool { return pe.Err == nil && pe.Claims != nil }); i >= 0 {
		noStorage = api.StorageManager.TakesUploads(ctx, planned[i].Claims.ChunkOwner) // the same for all
	}
	if noStorage != nil && !errors.Is(noStorage, storage.ErrNoStorage) {
		return nil, noStorage
	}

	resp := UploadSessionInitialize200JSONResponse{Entries: make([]FilesUploadEntryPlan, len(planned))}
	for i, pe := range planned {
		if pe.Err == nil && pe.Claims != nil && pe.Claims.Size > 0 {
			pe.Err = noStorage
		}
		out := FilesUploadEntryPlan{
			Ref: pe.Ref, Kind: FilesUploadEntryKind(pe.Kind), Status: Ok,
			Name: ptr(pe.Name),
		}
		if pe.ID != "" {
			out.Id = ptr(pe.ID)
		}
		switch {
		case pe.Err != nil:
			code, msg := entryError(pe.Err)
			out.Status, out.ErrorCode, out.Error, out.Name = Error, &code, &msg, nil
		case pe.Kind == fstransfer.EntryFolder:
		case pe.Claims != nil:
			tok, err := api.Tickets.Seal(ticket.KindUpload, uploadTicketTTL, pe.Claims)
			if err != nil {
				return nil, err
			}
			out.Ticket, out.VersionId, out.Action = &tok, ptr(pe.Claims.VersionID), ptr(FilesUploadAction(pe.Claims.Action))
		}
		resp.Entries[i] = out
	}
	return resp, nil
}

// UploadSessionChunks handles POST /files/uploadsession/chunks: presign and receipt chunks of any planned files.
func (api *RestAPI) UploadSessionChunks(ctx context.Context, request UploadSessionChunksRequestObject) (UploadSessionChunksResponseObject, error) {
	if request.Body == nil || len(request.Body.Items) == 0 {
		return UploadSessionChunks400JSONResponse{Message: ptr("items cannot be empty")}, nil
	}

	type item struct {
		claims fstransfer.UploadClaims
		hashes []string
		eof    bool
	}
	items := make([]item, len(request.Body.Items))
	total := 0
	sizes := map[fsops.ChunkID]int64{} // of every chunk
	owners := map[string]string{}      // by hash
	grant, limited := fileGrantFrom(ctx)
	var unique []fsops.ChunkID
	for i, it := range request.Body.Items {
		if err := api.Tickets.Open(ticket.KindUpload, it.Ticket, &items[i].claims); err != nil {
			return UploadSessionChunks401JSONResponse{Message: ptr(ticketMessage(err))}, nil
		}
		if left, err := api.leftSharedChunks(ctx, items[i].claims); err != nil {
			return nil, err
		} else if left {
			return UploadSessionChunks401JSONResponse{Message: ptr(ticketMessage(ticket.ErrExpired))}, nil
		}
		if limited && !(grant.MayWrite && grant.covers(items[i].claims.TenantID, items[i].claims.FileID)) {
			return UploadSessionChunks401JSONResponse{Message: ptr("the ticket is for another file")}, nil
		}
		items[i].hashes, items[i].eof = it.Hashes, deref(it.ContainsEofChunk)
		if len(it.Hashes) == 0 {
			return UploadSessionChunks400JSONResponse{Message: ptr("every item needs at least one hash")}, nil
		}
		total += len(it.Hashes)
		for k, h := range it.Hashes {
			size := fsops.ChunkLen(items[i].claims.Size, items[i].eof && k == len(it.Hashes)-1)
			if size < 1 {
				return UploadSessionChunks400JSONResponse{Message: ptr("an empty file has no chunks")}, nil
			}
			id := fsops.ChunkID{Hash: h, Owner: items[i].claims.ChunkOwner}
			if owner, ok := owners[h]; ok && owner != id.Owner {
				// Only if the setting changed between two tickets: the answer has room for one.
				return UploadSessionChunks400JSONResponse{Message: ptr(fmt.Sprintf("the chunk %s is in files that can't be uploaded in one call", h))}, nil
			}
			owners[h] = id.Owner
			if known, ok := sizes[id]; ok && known != size {
				return UploadSessionChunks400JSONResponse{Message: ptr(fmt.Sprintf("the chunk %s can't have both %d and %d bytes", h, known, size))}, nil
			} else if !ok {
				sizes[id] = size
				unique = append(unique, id)
			}
		}
	}
	if total > maxChunksPerCall {
		return UploadSessionChunks400JSONResponse{Message: ptr(fmt.Sprintf("at most %d hashes per call, got %d", maxChunksPerCall, total))}, nil
	}

	// Which chunks the store already holds (and so need no upload), in one lookup for the whole call.
	existing, err := api.ChunkStore.ReferenceExistingChunks(ctx, unique)
	if err != nil {
		return nil, fmt.Errorf("failed to query chunk store: %w", err)
	}
	missing := map[fsops.ChunkID]int64{}
	for _, id := range unique {
		if meta, ok := existing[id]; !ok || meta.State != fsops.ChunkStateValidated {
			missing[id] = sizes[id]
		} else {
			telemetry.UploadChunks.Add(ctx, 1, api.StorageManager.Kind(meta.StorageBackend), telemetry.Reused)
		}
	}
	urls := map[fsops.ChunkID]storage.Upload{}
	if len(missing) > 0 {
		if urls, err = api.StorageManager.GenerateChunkUploadURLs(ctx, missing); err != nil {
			return nil, fmt.Errorf("failed to generate upload URLs: %w", err)
		}
		for id := range missing {
			if _, ok := urls[id]; !ok {
				return nil, fmt.Errorf("missing presigned URL for chunk %s", id)
			}
		}
	}

	resp := UploadSessionChunks200JSONResponse{
		Uploads: make(map[string]FilesChunkUpload, len(urls)), Items: make([]FilesUploadChunksItemResult, len(items)),
	}
	for id, u := range urls {
		headers := u.Headers
		if headers == nil {
			headers = map[string]string{}
		}
		resp.Uploads[id.Hash] = FilesChunkUpload{Url: u.URL, Headers: headers}
	}
	for i, it := range items {
		receipts := make(map[string]string, len(it.hashes))
		for k, h := range it.hashes {
			receipts[h] = api.Tickets.Receipt(it.claims.VersionID, h, it.eof && k == len(it.hashes)-1)
		}
		resp.Items[i] = FilesUploadChunksItemResult{Receipts: receipts}
	}
	return resp, nil
}

// leftSharedChunks says whether an upload would share its chunks with other tenants, though its
// own tenant has a storage pool of its own by now. It has to begin again.
func (api *RestAPI) leftSharedChunks(ctx context.Context, c fstransfer.UploadClaims) (bool, error) {
	if c.ChunkOwner != fsops.SharedChunks {
		return false, nil
	}
	pool, err := api.StorageManager.Pool(ctx, c.TenantID)
	return pool != "", err
}

func ticketMessage(err error) string {
	if errors.Is(err, ticket.ErrExpired) {
		return "ticket expired"
	}
	return "invalid ticket"
}

// UploadSessionCommit handles POST /files/uploadsession/commit: commit finished files.
func (api *RestAPI) UploadSessionCommit(ctx context.Context, request UploadSessionCommitRequestObject) (UploadSessionCommitResponseObject, error) {
	if request.Body == nil || len(request.Body.Files) == 0 {
		return UploadSessionCommit400JSONResponse{Message: ptr("files cannot be empty")}, nil
	}
	files := request.Body.Files
	results := make([]FilesUploadCommitResult, len(files))
	fail := func(i int, ref string, code FilesEntryErrorCode, msg string) {
		results[i] = FilesUploadCommitResult{Ref: ref, Ok: false, ErrorCode: &code, Error: &msg}
	}

	// Check each ticket and its chunk receipts in memory: no lookup needed. The
	// last chunk must carry the final-chunk receipt, and no other may.
	var commits []fstransfer.UploadCommit
	var at []int // request index of each commit
	var holder *authz.Principal
	var holderKey string
	grant, limited := fileGrantFrom(ctx)
	for i, f := range files {
		var claims fstransfer.UploadClaims
		if err := api.Tickets.Open(ticket.KindUpload, f.Ticket, &claims); err != nil {
			fail(i, "", Invalid, ticketMessage(err))
			continue
		}
		if left, err := api.leftSharedChunks(ctx, claims); err != nil {
			return nil, err
		} else if left {
			fail(i, claims.Ref, Invalid, ticketMessage(ticket.ErrExpired))
			continue
		}
		if limited && !(grant.MayWrite && grant.covers(claims.TenantID, claims.FileID)) {
			fail(i, claims.Ref, Forbidden, "the ticket is for another file")
			continue
		}
		hashes := make([]string, len(f.Chunks))
		bad := -1
		for k, ch := range f.Chunks {
			if !api.Tickets.ReceiptValid(claims.VersionID, ch.Hash, k == len(f.Chunks)-1, ch.Receipt) {
				bad = k
				break
			}
			hashes[k] = ch.Hash
		}
		if bad >= 0 {
			fail(i, claims.Ref, Invalid, fmt.Sprintf("unauthorized or invalid receipt for chunk index %d (%s)", bad, f.Chunks[bad].Hash))
			continue
		}

		// Commit as the user the ticket was issued to, with their access today.
		key := claims.TenantID + "/" + claims.UserID
		if holder == nil {
			caller, err := api.Actors.ForUser(ctx, claims.TenantID, claims.UserID)
			if err != nil {
				fail(i, claims.Ref, Forbidden, "unauthorized")
				continue
			}
			holder, holderKey = &caller.Principal, key
		} else if key != holderKey {
			fail(i, claims.Ref, Forbidden, "tickets in one commit must belong to one user")
			continue
		}
		claims.MimeType = cleanMimeType(deref(f.MimeType))
		commits = append(commits, fstransfer.UploadCommit{Claims: claims, HexHashes: hashes})
		at = append(at, i)
	}

	if len(commits) > 0 {
		res, err := api.Transfers.CommitUploads(api.asTicketHolder(ctx, *holder), *holder, commits)
		if err != nil {
			telemetry.UploadFiles.Add(ctx, len(commits), telemetry.Outcome(err))
			if errors.Is(err, apperr.ErrInvalid) {
				return UploadSessionCommit400JSONResponse{Message: ptr(err.Error())}, nil
			}
			return nil, err
		}
		for k, r := range res {
			i := at[k]
			telemetry.UploadFiles.Add(ctx, 1, telemetry.Outcome(r.Err))
			if r.Err != nil {
				code, msg := entryError(r.Err)
				fail(i, r.Ref, code, msg)
				continue
			}
			results[i] = FilesUploadCommitResult{
				Ref: r.Ref, Ok: true, FileId: ptr(r.FileID), VersionId: ptr(r.VersionID),
				Replayed: ptr(r.Replayed),
			}
		}
	}
	return UploadSessionCommit200JSONResponse{Results: results}, nil
}

// asTicketHolder says for the audit log whose ticket a request without a sign-in has.
func (api *RestAPI) asTicketHolder(ctx context.Context, p authz.Principal) context.Context {
	if audit.By(ctx, p.UserID) || !audit.Wanted(ctx, p.TenantID) {
		return ctx
	}
	who := audit.User(p.UserID, "")
	if u, err := api.UserStore.Get(ctx, p.TenantID, p.UserID); err == nil {
		who.Name = u.Email
	}
	return audit.As(ctx, p.TenantID, who, audit.Party{Type: "upload_ticket"})
}

// DownloadSessionInitialize handles POST /files/downloadsession/init: list a download and issue tickets.
func (api *RestAPI) DownloadSessionInitialize(ctx context.Context, request DownloadSessionInitializeRequestObject) (DownloadSessionInitializeResponseObject, error) {
	body := request.Body
	if body == nil {
		return DownloadSessionInitialize400JSONResponse{Message: ptr("missing request body")}, nil
	}
	var principal authz.Principal
	if g, ok := fileGrantFrom(ctx); ok {
		// Only the token's file, as it is now. Not what anyone may open either.
		if len(body.Items) != 1 || body.Items[0].Id != g.FileID || body.Items[0].VersionId != nil || body.Cursor != nil {
			if len(body.Items) == 1 {
				api.FSOps.Refused(ctx, body.Items[0].Id, errOtherFile)
			}
			return DownloadSessionInitialize404JSONResponse{}, nil
		}
		principal = g.principal
	} else {
		// Visitors without a session may download what is shared publicly.
		var err error
		if principal, err = api.Actors.PrincipalOrAnonymous(ctx); err != nil {
			return nil, err
		}
	}
	sel := make([]fstransfer.DownloadSelection, len(body.Items))
	for i, it := range body.Items {
		sel[i] = fstransfer.DownloadSelection{ID: it.Id, VersionID: deref(it.VersionId)}
	}
	listing, err := api.Transfers.ListForDownload(ctx, principal, sel, deref(body.Cursor), int(deref(body.Limit)))
	if err != nil {
		telemetry.DownloadFiles.Add(ctx, 1, telemetry.Outcome(err))
		switch {
		case errors.Is(err, apperr.ErrInvalid):
			return DownloadSessionInitialize400JSONResponse{Message: ptr(err.Error())}, nil
		case errors.Is(err, apperr.ErrNotFound), errors.Is(err, apperr.ErrForbidden):
			// Whether it is missing or merely off limits is not for the caller to learn.
			return DownloadSessionInitialize404JSONResponse{}, nil
		}
		return nil, err
	}

	expires := time.Now().Add(downloadTicketTTL)
	resp := DownloadSessionInitialize200JSONResponse{
		Entries: make([]FilesDownloadEntry, len(listing.Entries)), Skipped: int32(listing.Skipped),
		TicketsExpireAt: expires.Unix(),
	}
	if listing.NextCursor != "" {
		resp.NextCursor = &listing.NextCursor
	}
	var opened []*fsops.File
	for i, en := range listing.Entries {
		out := FilesDownloadEntry{Kind: FilesDownloadEntryKind(en.Kind), Path: en.Path}
		if en.File != nil {
			tok, err := api.Tickets.Seal(ticket.KindDownload, downloadTicketTTL, claimsFor(en.File))
			if err != nil {
				return nil, err
			}
			opened = append(opened, en.File)
			out.FileId, out.VersionId = ptr(en.File.ID), ptr(en.File.VersionID)
			telemetry.DownloadFiles.Add(ctx, 1, "ok")
			out.Size, out.MimeType, out.Ticket = ptr(en.File.Size), ptr(en.File.MimeType), &tok
		}
		resp.Entries[i] = out
	}
	api.FSOps.Opened(ctx, opened...)
	return resp, nil
}

func presigned(u storage.DownloadURL) FilesDownloadSessionPresignedChunk {
	return FilesDownloadSessionPresignedChunk{DownloadUrl: u.URL, ExpiresAt: u.ExpiresAt.Unix()}
}

func unique[T comparable](in []T) []T {
	seen := make(map[T]struct{}, len(in))
	out := make([]T, 0, len(in))
	for _, s := range in {
		if _, ok := seen[s]; !ok {
			seen[s] = struct{}{}
			out = append(out, s)
		}
	}
	return out
}

// DownloadSessionChunks handles POST /files/downloadsession/chunks: presign chunks of any ticketed files.
func (api *RestAPI) DownloadSessionChunks(ctx context.Context, request DownloadSessionChunksRequestObject) (DownloadSessionChunksResponseObject, error) {
	if request.Body == nil || len(request.Body.Items) == 0 {
		return DownloadSessionChunks400JSONResponse{Message: ptr("items cannot be empty")}, nil
	}

	total := 0
	grant, limited := fileGrantFrom(ctx)
	resolved := make([]map[int32]fsops.ChunkID, len(request.Body.Items))
	files := make([]int64, len(request.Body.Items)) // their sizes
	var all []fsops.ChunkID
	for i, it := range request.Body.Items {
		var claims downloadClaims
		if err := api.Tickets.Open(ticket.KindDownload, it.Ticket, &claims); err != nil {
			return DownloadSessionChunks401JSONResponse{Message: ptr(ticketMessage(err))}, nil
		}
		if limited && !grant.covers(claims.TenantID, claims.FileID) {
			return DownloadSessionChunks401JSONResponse{Message: ptr("the ticket is for another file")}, nil
		}
		if total += len(it.Indices); total > maxChunksPerCall {
			return DownloadSessionChunks400JSONResponse{Message: ptr(fmt.Sprintf("at most %d indices per call", maxChunksPerCall))}, nil
		}
		files[i] = claims.Size
		ref, err := fsops.ParseManifestRef(claims.Manifest)
		if err != nil {
			return DownloadSessionChunks401JSONResponse{Message: ptr("invalid ticket")}, nil
		}
		chunks, err := api.resolveChunkIndices(ctx, ref, it.Indices)
		if err != nil {
			return nil, fmt.Errorf("failed to read file manifest: %w", err)
		}
		resolved[i] = chunks
		all = slices.AppendSeq(all, maps.Values(chunks))
	}

	urls, err := api.StorageManager.GenerateChunkDownloadURLs(ctx, unique(all))
	if err != nil {
		return nil, fmt.Errorf("failed to generate chunk download URLs: %w", err)
	}
	resp := DownloadSessionChunks200JSONResponse{Items: make([]FilesDownloadChunksItemResult, len(resolved))}
	for i, ids := range resolved {
		chunks := make(map[string]FilesDownloadSessionPresignedChunk, len(ids))
		processing := []int32{}
		for idx, id := range ids {
			if u, ok := urls[id]; ok {
				chunks[strconv.Itoa(int(idx))] = presigned(u)
				telemetry.DownloadBytes.Add(ctx, int(fsops.ChunkLen(files[i], int64(idx) == (files[i]-1)/fsops.ChunkSize)))
			} else {
				processing = append(processing, idx)
			}
		}
		telemetry.DownloadChunks.Add(ctx, len(chunks), telemetry.LinkGiven)
		telemetry.DownloadChunks.Add(ctx, len(processing), telemetry.StillProcessing)
		slices.Sort(processing)
		resp.Items[i] = FilesDownloadChunksItemResult{Chunks: chunks, Processing: processing}
	}
	return resp, nil
}

// DownloadSessionRefresh handles POST /files/downloadsession/refresh: renew tickets after re-checking access.
func (api *RestAPI) DownloadSessionRefresh(ctx context.Context, request DownloadSessionRefreshRequestObject) (DownloadSessionRefreshResponseObject, error) {
	if request.Body == nil || len(request.Body.Tickets) == 0 {
		return DownloadSessionRefresh400JSONResponse{Message: ptr("tickets cannot be empty")}, nil
	}
	var principal authz.Principal
	grant, limited := fileGrantFrom(ctx)
	if limited {
		principal = grant.principal
	} else {
		var err error
		if principal, err = api.Actors.PrincipalOrAnonymous(ctx); err != nil {
			return nil, err
		}
	}

	tickets := request.Body.Tickets
	results := make([]FilesDownloadRefreshedTicket, len(tickets))
	claims := make([]*downloadClaims, len(tickets))
	var sel []fstransfer.DownloadSelection
	seen := map[string]bool{}
	for i, t := range tickets {
		var c downloadClaims
		if err := api.Tickets.OpenExpired(ticket.KindDownload, t, &c, refreshGrace); err != nil {
			results[i] = FilesDownloadRefreshedTicket{ErrorCode: ptr(Invalid), Error: ptr(ticketMessage(err))}
			continue
		}
		if limited && !grant.covers(c.TenantID, c.FileID) {
			results[i] = FilesDownloadRefreshedTicket{ErrorCode: ptr(NotFound), Error: ptr("the ticket is for another file")}
			continue
		}
		claims[i] = &c
		if key := c.FileID + "@" + c.VersionID; !seen[key] {
			seen[key] = true
			sel = append(sel, fstransfer.DownloadSelection{ID: c.FileID, VersionID: c.VersionID})
		}
	}

	// One access check for everything being renewed.
	current := map[string]*fsops.File{}
	if len(sel) > 0 {
		listing, err := api.Transfers.ListForDownload(ctx, principal, sel, "", fstransfer.MaxListLimit)
		if err != nil && !errors.Is(err, apperr.ErrNotFound) && !errors.Is(err, apperr.ErrForbidden) {
			return nil, err
		}
		if listing != nil {
			for _, en := range listing.Entries {
				if en.File != nil {
					current[en.File.ID+"@"+en.File.VersionID] = en.File
				}
			}
		}
	}

	expires := time.Now().Add(downloadTicketTTL)
	for i, c := range claims {
		if c == nil {
			continue
		}
		f := current[c.FileID+"@"+c.VersionID]
		if f == nil {
			results[i] = FilesDownloadRefreshedTicket{ErrorCode: ptr(NotFound), Error: ptr("no longer available")}
			continue
		}
		tok, err := api.Tickets.Seal(ticket.KindDownload, downloadTicketTTL, claimsFor(f))
		if err != nil {
			return nil, err
		}
		results[i] = FilesDownloadRefreshedTicket{Ticket: &tok}
	}
	return DownloadSessionRefresh200JSONResponse{Tickets: results, TicketsExpireAt: expires.Unix()}, nil
}

// resolveChunkIndices looks up the chunk at each requested chunk index.
// Clients ask for consecutive runs, so the indices are read run by run, which
// keeps a batch to a page or two of the manifest.
func (api *RestAPI) resolveChunkIndices(ctx context.Context, ref fsops.ManifestRef, indices []int32) (map[int32]fsops.ChunkID, error) {
	total := int32(ref.Chunks())
	valid := make([]int32, 0, len(indices))
	for _, idx := range indices {
		if idx >= 0 && idx < total {
			valid = append(valid, idx)
		}
	}
	slices.Sort(valid)
	valid = slices.Compact(valid)

	out := make(map[int32]fsops.ChunkID, len(valid))
	for i := 0; i < len(valid); {
		j := i + 1
		for j < len(valid) && valid[j] == valid[j-1]+1 {
			j++
		}
		chunks, err := api.FSOps.Chunks(ctx, ref, int(valid[i]), j-i)
		if err != nil {
			return nil, err
		}
		for k, id := range chunks {
			out[valid[i]+int32(k)] = id
		}
		i = j
	}
	return out, nil
}
