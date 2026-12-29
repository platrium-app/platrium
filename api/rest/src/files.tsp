import "@typespec/http";
import "./errors.tsp";

using TypeSpec.Http;

namespace Platrium.Files;

/* Custom Scalar Validation Types */

@doc("Strict SHA-256 Hex Hash validation pattern (64 characters, lowercase hex)")
@pattern("^[a-f0-9]{64}$")
scalar ChunkHash extends string;

/* Shared */

@doc("Why one entry of a batch could not be processed. The rest of the batch is unaffected.")
enum EntryErrorCode {
    not_found: "not_found",
    forbidden: "forbidden",
    conflict: "conflict",
    @doc("The drive, or the organization, has not enough space left.")
    storage_full: "storage_full",
    invalid: "invalid",
    internal: "internal",
}

/* Upload Session Core Models */

@doc("What an entry of an upload is.")
enum UploadEntryKind {
    file: "file",
    folder: "folder",
}

@doc("One file or folder to upload.")
model UploadEntry {
    @doc("Your name for this entry, unique within the request. Results carry it back.")
    ref: string;

    kind: UploadEntryKind;

    @doc("An existing folder or drive to put the entry in. Exactly one of parent_id and parent_ref is required, except for an explicit new version (file_id).")
    parent_id?: string;

    @doc("A folder entry earlier in this request to put this entry in.")
    parent_ref?: string;

    @doc("Name of the file or folder. Names need not be unique: items are addressed by ID. Ignored with file_id.")
    name?: string;

    @doc("Size of the file in bytes. Zero is allowed. Max size 2TiB. Required for files.")
    @maxValue(2199023255552)
    @minValue(0)
    file_size?: int64;

    @doc("An existing file to add a new version to, whatever its name. Needs base_version_id, force or lock_id.")
    file_id?: string;

    @doc("The version the new content was made from. The commit fails with a conflict if the file has moved on since.")
    base_version_id?: string;

    @doc("With file_id: replace whatever version is current, even if it is not base_version_id. That version stays in the history, marked as replaced without having been seen.")
    force?: boolean;

    @doc("With file_id: the lock you hold on the file, instead of base_version_id and force. The new content counts as made from the lock's base version, and the lock moves on to the new one. If somebody else saved in between, their version stays in the history, marked as replaced without having been seen. A conflict if the file doesn't have this lock.")
    lock_id?: string;

    @doc("Optional label for the version this upload creates, such as 'Sent to client'. Up to 255 characters.")
    version_name?: string;
}

model UploadSessionInitRequest {
    @doc("The files and folders to plan. A folder must come before anything that names it as parent_ref.")
    @minItems(1)
    @maxItems(1000)
    entries: UploadEntry[];
}

@doc("The outcome for one entry of an upload plan.")
enum UploadEntryStatus {
    @doc("Planned. Files carry a ticket to upload against.")
    ok: "ok",
    error: "error",
}

@doc("What committing a planned file will do.")
enum UploadAction {
    create: "create",
    new_version: "new_version",
}

model UploadEntryPlan {
    @doc("The ref the entry was sent with.")
    ref: string;

    kind: UploadEntryKind;
    status: UploadEntryStatus;

    @doc("For a folder, the ID of the folder that was created. For a file, the file that will be created or versioned.")
    id?: string;

    @doc("For a file: what committing it does.")
    action?: UploadAction;

    @doc("The name the entry has.")
    name?: string;

    @doc("For a file: the version the upload creates. Chunk receipts are bound to it.")
    version_id?: string;

    @doc("For a file: the signed ticket that authorizes uploading it. Send it with the chunks and the commit. It holds the plan, so nothing is remembered server-side.")
    ticket?: string;

    error_code?: EntryErrorCode;
    error?: string;
}

model UploadSessionInitResponse {
    @statusCode _: 200;

    @doc("One plan per requested entry, in request order.")
    entries: UploadEntryPlan[];
}

model UploadChunksItem {
    @doc("The ticket of the file these chunks belong to.")
    ticket: string;

    @doc("SHA-256 hashes of this file's chunks to authorize, in file order.")
    @minItems(1)
    @maxItems(512)
    hashes: ChunkHash[];

    @doc("Set when the last hash is the final chunk of the file. That chunk may be smaller than 4MiB.")
    contains_eof_chunk?: boolean;
}

model UploadSessionChunksRequest {
    @doc("Chunks of one or many files. At most 512 hashes in total across all items.")
    @minItems(1)
    @maxItems(512)
    items: UploadChunksItem[];
}

model UploadChunksItemResult {
    @doc("Maps each requested hash to its HMAC receipt, bound to this file's upload.")
    receipts: Record<string>;
}

@doc("Where to send the bytes of a chunk.")
model ChunkUpload {
    @doc("Send the bytes here with an HTTP PUT. The URL authorizes that by itself, so send no other credentials.")
    url: string;

    @doc("Headers to send exactly like this. The upload is refused without them.")
    headers: Record<string>;
}

model UploadSessionChunksResponse {
    @statusCode _: 200;

    @doc("Where to PUT each chunk that still needs uploading, keyed by hash. A chunk that already exists has no entry, and a chunk that appears in several files has just one.")
    uploads: Record<ChunkUpload>;

    @doc("One result per request item, in order.")
    items: UploadChunksItemResult[];
}

model UploadSessionCommitChunk {
    @doc("SHA-256 Hash of Chunk Previously used to obtain Presign Status")
    hash: ChunkHash;

    @doc("Cryptographic HMAC receipt authorized by the server for this chunk")
    receipt: string;
}

model UploadCommitItem {
    @doc("The ticket of the file being committed.")
    ticket: string;

    @doc("Strictly ordered chunks of the file. Empty for an empty file. Max items support a 2TiB file.")
    @maxItems(524288)
    chunks: UploadSessionCommitChunk[];

    @doc("MIME type of the content, as the client determined it from the file's first bytes (such as application/pdf). Anything unrecognized or malformed is stored as application/octet-stream.")
    mime_type?: string;
}

model UploadSessionCommitRequest {
    @doc("The files to commit. They need not be the whole plan: commit as files finish.")
    @minItems(1)
    @maxItems(1000)
    files: UploadCommitItem[];
}

model UploadCommitResult {
    @doc("The ref of the entry, from its ticket.")
    ref: string;

    @doc("ok if the file was committed, or had already been (replayed).")
    ok: boolean;

    file_id?: string;
    version_id?: string;

    @doc("True if this ticket had already been committed: nothing was written, and the original result is returned.")
    replayed?: boolean;

    error_code?: EntryErrorCode;
    error?: string;
}

model UploadSessionCommitResponse {
    @statusCode _: 200;

    @doc("One result per file, in request order. A failure is reported on its file and leaves the rest alone.")
    results: UploadCommitResult[];
}

/* Upload Session Routes */

@route("/files/uploadsession")
@tag("Files")
interface UploadSession {
    @route("/init")
    @post
    @summary("Plan an upload of files and folders")
    @doc("Plans a batch of files and folders in one request: checks access once for the whole batch, creates the folders and returns a signed ticket per file. A single file is a batch of one.")
    initialize(@body body: UploadSessionInitRequest):
        | UploadSessionInitResponse
        | Platrium.Errors.BadRequest
        | Platrium.Errors.Unauthorized
        | Platrium.Errors.EngineInternal;

    @route("/chunks")
    @post
    @summary("Presign chunks of one or many files")
    @doc("Batch request presigned URLs and cryptographic authorization receipts for chunks of any of the planned files.")
    chunks(@body body: UploadSessionChunksRequest):
        | UploadSessionChunksResponse
        | Platrium.Errors.BadRequest
        | Platrium.Errors.Unauthorized
        | Platrium.Errors.EngineInternal;

    @route("/commit")
    @post
    @summary("Commit uploaded files")
    @doc("Commits files whose chunks are uploaded, using the tickets and receipts. New files and versions appear only now. The reply has one result per file.")
    commit(@body body: UploadSessionCommitRequest):
        | UploadSessionCommitResponse
        | Platrium.Errors.BadRequest
        | Platrium.Errors.Unauthorized
        | Platrium.Errors.EngineInternal;
}

/* Download Session Core Models */

model DownloadSelection {
    @doc("ID of a file or folder to download.")
    id: string;

    @doc("ID of an older version of the file to download. If not provided, the current version. Ignored for a folder.")
    version_id?: string;
}

model DownloadSessionInitRequest {
    @doc("Files and folders to download. Folders are expanded, a page at a time.")
    @minItems(1)
    @maxItems(1000)
    items: DownloadSelection[];

    @doc("Continues a previous listing: the next_cursor of the last response.")
    cursor?: string;

    @doc("Most entries in one page. Defaults to 500.")
    @minValue(1)
    @maxValue(1000)
    limit?: int32;
}

@doc("What an entry of a download is.")
enum DownloadEntryKind {
    file: "file",
    folder: "folder",
}

model DownloadSessionPresignedChunk {
    @doc("The client-direct Presigned download URL for the chunk.")
    download_url: string;

    @doc("Unix time in seconds after which the URL stops working. Until then it can be reused for any number of ranges of the chunk.")
    expires_at: int64;
}

model DownloadEntry {
    kind: DownloadEntryKind;

    @doc("Path relative to the selection, '/'-separated, such as 'Photos/Trip/beach.jpg'.")
    path: string;

    file_id?: string;

    @doc("The version that will be downloaded.")
    version_id?: string;

    @doc("Size of the file in bytes.")
    size?: int64;

    mime_type?: string;

    @doc("A signed ticket for reading this version of this file. Send it to the chunks endpoint. It grants read access until it expires.")
    ticket?: string;
}

model DownloadSessionInitResponse {
    @statusCode _: 200;

    @doc("This page of the listing: every file with a ticket, and every folder so empty ones can be recreated.")
    entries: DownloadEntry[];

    @doc("Pass as cursor to get the next page. Absent when the listing is complete.")
    next_cursor?: string;

    @doc("How many items were left out because you can see them but may not download them.")
    skipped: int32;

    @doc("Unix time in seconds after which the tickets stop working. Refresh them before then to keep going.")
    tickets_expire_at: int64;
}

model DownloadChunksItem {
    @doc("Ticket of the file to read from.")
    ticket: string;

    @doc("Chunk indices to presign. Capped at 512 across all items.")
    @minItems(1)
    @maxItems(512)
    indices: int32[];
}

model DownloadSessionChunksRequest {
    @doc("Chunks of one or many files.")
    @minItems(1)
    @maxItems(512)
    items: DownloadChunksItem[];
}

model DownloadChunksItemResult {
    @doc("Maps each requested index (as string) to its presigned chunk download details. Indices past the end of the file are left out.")
    chunks: Record<DownloadSessionPresignedChunk>;

    @doc("Requested indices whose chunk the storage hasn't confirmed yet, which is usual right after an upload. Ask for them again in a moment.")
    processing: int32[];
}

model DownloadSessionChunksResponse {
    @statusCode _: 200;

    @doc("One result per request item, in order.")
    items: DownloadChunksItemResult[];
}

model DownloadRefreshRequest {
    @doc("Tickets to renew, including ones that expired recently.")
    @minItems(1)
    @maxItems(1000)
    tickets: string[];
}

model DownloadRefreshedTicket {
    @doc("A fresh ticket, if access is still allowed.")
    ticket?: string;

    error_code?: EntryErrorCode;
    error?: string;
}

model DownloadSessionRefreshResponse {
    @statusCode _: 200;

    @doc("One result per ticket, in order.")
    tickets: DownloadRefreshedTicket[];
    tickets_expire_at: int64;
}

/* Download Session Routes */

@route("/files/downloadsession")
@tag("Files")
interface DownloadSession {
    @route("/init")
    @post
    @summary("List a download and get tickets")
    @doc("Lists the files and folders a download covers, a page at a time, with a signed ticket per file. Checks access once per page. A single file is a selection of one.")
    initialize(
        @body body: DownloadSessionInitRequest
    ):
        | DownloadSessionInitResponse
        | Platrium.Errors.BadRequest
        | Platrium.Errors.EngineInternal
        | Platrium.Errors.NotFound;

    @route("/chunks")
    @post
    @summary("Presign chunks for download")
    @doc("Generates time-bound client-direct download URLs for chunk indices of one or many files, using their tickets. Needs no session: the tickets are the grant.")
    chunks(
        @body body: DownloadSessionChunksRequest
    ):
        | DownloadSessionChunksResponse
        | Platrium.Errors.BadRequest
        | Platrium.Errors.EngineInternal
        | Platrium.Errors.Unauthorized;

    @route("/refresh")
    @post
    @summary("Renew download tickets")
    @doc("Re-checks access and returns fresh tickets for ones about to expire (or that expired recently). This is how a long download keeps going: tickets are short-lived so that removing someone's access takes effect quickly.")
    refresh(
        @body body: DownloadRefreshRequest
    ):
        | DownloadSessionRefreshResponse
        | Platrium.Errors.BadRequest
        | Platrium.Errors.Unauthorized
        | Platrium.Errors.EngineInternal;
}

/* File Tokens */

model FileTokenRequest {
    @doc("The file the token opens.")
    file_id: string;

    @doc("Whether the token may also save new versions of the file. Needs edit access to it.")
    may_write?: boolean;

    @doc("How long the token works, in seconds. Defaults to an hour. At most 12 hours.")
    @minValue(60)
    @maxValue(43200)
    lifetime?: int32;
}

model FileTokenResponse {
    @statusCode _: 200;

    @doc("The token. It is only shown here.")
    token: string;

    ends_at: utcDateTime;
}

@doc("What a file token is for.")
model FileTokenInfo {
    @statusCode _: 200;

    file_id: string;
    name: string;

    @doc("Size of the current version in bytes.")
    size: int64;

    mime_type: string;

    @doc("The current version.")
    version_id: string;

    @doc("Whether the token can save a new version now. False if the user may no longer edit the file.")
    may_write: boolean;

    @doc("Whose drive the file is in: a user's ID, or the drive's own if it is a shared one.")
    owner_id: string;

    @doc("Who the token acts as.")
    user_id: string;

    user_name: string;
    ends_at: utcDateTime;
}

@route("/files/token")
@tag("Files")
interface FileToken {
    @post
    @summary("Create a token for one file")
    @doc("Creates a token that opens one file and nothing else, for a tool that should not get the user's own token. Not with a file token. It is accepted by the upload and download sessions and the file's lock, for that file only, and by GET /files/token. It never gives more than the user has at that moment.")
    create(@body body: FileTokenRequest):
        | FileTokenResponse
        | Platrium.Errors.BadRequest
        | Platrium.Errors.Unauthorized
        | Platrium.Errors.NotFound
        | Platrium.Errors.Forbidden
        | Platrium.Errors.EngineInternal;

    @get
    @summary("Describe the file token sent")
    @doc("Says what the file token of this request opens. Only with a file token.")
    describe():
        | FileTokenInfo
        | Platrium.Errors.Unauthorized
        | Platrium.Errors.NotFound
        | Platrium.Errors.EngineInternal;
}

/* File Locks */

@doc("Says that somebody works on a file.")
model FileLock {
    @doc("Chosen by whoever took the lock. People who work on a file together share it.")
    lock_id: string;

    @doc("Who took it.")
    user_id: string;

    user_name: string;

    @doc("What they took it with, such as the name of an editor.")
    holder?: string;

    @doc("The version that the next save with this lock counts as made from.")
    base_version_id: string;

    @doc("When it ends, unless it is renewed.")
    ends_at: utcDateTime;
}

model FileLockRequest {
    file_id: string;

    @doc("The lock to take: 1 to 1024 printable ASCII characters. Choose something that nobody else would.")
    lock_id: string;

    @doc("The lock that the file must have now. The same ID as lock_id renews a lock, and another one replaces that lock. Without it, the file must have no lock, or lock_id already.")
    replaces?: string;

    @doc("What takes the lock, such as the name of an editor. Up to 255 characters.")
    holder?: string;
}

model FileLockResponse {
    @statusCode _: 200;

    @doc("Absent if the file has no lock.")
    lock?: FileLock;
}

model FileLockReleased {
    @statusCode _: 204;
}

@doc("The file doesn't have the expected lock.")
@error
model FileLockConflict {
    @statusCode _: 409;
    message?: string;

    @doc("The one it has. Absent if it has none.")
    lock?: FileLock;
}

@route("/files/lock")
@tag("Files")
interface FileLocks {
    @get
    @summary("Look at a file's lock")
    @doc("Says who works on a file. With a file token, only for its file.")
    read(@query file_id: string):
        | FileLockResponse
        | Platrium.Errors.Unauthorized
        | Platrium.Errors.NotFound
        | Platrium.Errors.EngineInternal;

    @post
    @summary("Lock a file")
    @doc("Takes, renews or replaces a file's lock, which ends after 30 minutes. A lock tells others that somebody works on the file. It doesn't stop them from saving. Needs edit access.")
    take(@body body: FileLockRequest):
        | FileLockResponse
        | Platrium.Errors.BadRequest
        | Platrium.Errors.Unauthorized
        | Platrium.Errors.Forbidden
        | Platrium.Errors.NotFound
        | FileLockConflict
        | Platrium.Errors.EngineInternal;

    @delete
    @summary("Release a file's lock")
    @doc("Takes a lock off a file. Whoever may edit the file and knows the lock's ID can do that.")
    release(@query file_id: string, @query lock_id: string):
        | FileLockReleased
        | Platrium.Errors.Unauthorized
        | Platrium.Errors.Forbidden
        | Platrium.Errors.NotFound
        | FileLockConflict
        | Platrium.Errors.EngineInternal;
}

/* Thumbnails */

model FileThumbnailResponse {
    @statusCode _: 200;

    @doc("A version's thumbnail stays the same, so it may be kept if version_id was sent.")
    @header cacheControl: string;

    @header contentType: "image/jpeg";
    @body picture: bytes;
}

@route("/files/thumbnail")
@tag("Files")
interface FileThumbnail {
    @get
    @summary("Get a file's thumbnail")
    @doc("Returns a small picture of a file, with 512 pixels on its longer side at most. Files whose hasThumbnail is true in the GraphQL API have one. Needs download access.")
    read(
        @query file_id: string,

        @doc("The current version, if it is absent. Whoever isn't signed in only gets that one.")
        @query version_id?: string,
    ):
        | FileThumbnailResponse
        | Platrium.Errors.Unauthorized
        | Platrium.Errors.Forbidden
        | Platrium.Errors.NotFound
        | Platrium.Errors.EngineInternal;
}
