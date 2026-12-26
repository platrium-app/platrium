//! The requests of an editor.

use axum::Json;
use axum::extract::{Path, Request, State};
use axum::http::{StatusCode, header};
use axum::response::{IntoResponse, Response};
use utoipa_axum::router::OpenApiRouter;
use utoipa_axum::routes;

use super::headers::{self, Refusal};
use super::info::FileInfo;
use super::locks;
use crate::shared::Shared;
use crate::shared::error::Error;
use crate::shared::openapi::{Content, Refusals};
use crate::shared::upload::{self, Base};

pub fn router() -> OpenApiRouter<Shared> {
    OpenApiRouter::new().routes(routes!(check_file_info, change_lock)).routes(routes!(get_file, put_file))
}

/// CheckFileInfo
///
/// Tells an editor about the file and what the user may do with it. See
/// [Microsoft's page](https://learn.microsoft.com/microsoft-365/cloud-storage-partner-program/rest/files/checkfileinfo).
#[utoipa::path(
    get,
    path = "/wopi/files/{id}",
    tag = "WOPI",
    operation_id = "check-file-info",
    params(("id" = String, Path, description = "The file of the token.")),
    responses((status = 200, description = "The file.", body = FileInfo), (status = 500, description = "The engine or storage failed."), Refusals),
)]
async fn check_file_info(State(shared): State<Shared>, Path(id): Path<String>, request: Request) -> Result<Json<FileInfo>, Refusal> {
    let engine = shared.engine(request.headers(), request.uri().query())?;
    Ok(Json(engine.info(&id).await?.into()))
}

/// Lock, Unlock and GetLock
///
/// Changes the file's lock, or says which one it has. A lock ends after 30 minutes unless it is
/// refreshed. See Microsoft's pages on
/// [Lock](https://learn.microsoft.com/microsoft-365/cloud-storage-partner-program/rest/files/lock),
/// [RefreshLock](https://learn.microsoft.com/microsoft-365/cloud-storage-partner-program/rest/files/refreshlock),
/// [Unlock](https://learn.microsoft.com/microsoft-365/cloud-storage-partner-program/rest/files/unlock),
/// [UnlockAndRelock](https://learn.microsoft.com/microsoft-365/cloud-storage-partner-program/rest/files/unlockandrelock) and
/// [GetLock](https://learn.microsoft.com/microsoft-365/cloud-storage-partner-program/rest/files/getlock).
#[utoipa::path(
    post,
    path = "/wopi/files/{id}",
    tag = "WOPI",
    operation_id = "change-lock",
    params(
        ("id" = String, Path, description = "The file of the token. The token must allow writing, but for `GET_LOCK`."),
        ("X-WOPI-Override" = String, Header, description = "`LOCK`, `REFRESH_LOCK`, `UNLOCK` or `GET_LOCK`."),
        ("X-WOPI-Lock" = Option<String>, Header, description = "The ID of the lock. For all but `GET_LOCK`."),
        ("X-WOPI-OldLock" = Option<String>, Header, description = "With `LOCK`: the lock that the new one replaces."),
    ),
    responses(
        (status = 200, description = "Done.", headers(
            ("X-WOPI-Lock" = String, description = "For `GET_LOCK`: the file's lock. Empty if it has none."),
            ("X-WOPI-ItemVersion" = String, description = "For `LOCK` and `UNLOCK`: the current version."),
        )),
        (status = 400, description = "No `X-WOPI-Lock`, or one that can't be a lock's ID."),
        (status = 409, description = "The file has another lock, or none.", headers(("X-WOPI-Lock" = String, description = "The file's lock. Empty if it has none."))),
        (status = 501, description = "Another `X-WOPI-Override`."),
        (status = 500, description = "The engine or storage failed."),
        Refusals,
    ),
)]
async fn change_lock(State(shared): State<Shared>, Path(id): Path<String>, request: Request) -> Result<Response, Refusal> {
    let engine = shared.engine(request.headers(), request.uri().query())?;
    locks::change(&engine, id, request.headers()).await
}

/// GetFile
///
/// Sends the current version of the file. See
/// [Microsoft's page](https://learn.microsoft.com/microsoft-365/cloud-storage-partner-program/rest/files/getfile).
#[utoipa::path(
    get,
    path = "/wopi/files/{id}/contents",
    tag = "WOPI",
    operation_id = "get-file",
    params(
        ("id" = String, Path, description = "The file of the token."),
        ("X-WOPI-MaxExpectedSize" = Option<i64>, Header, description = "The largest file that the editor takes. 4 GB if left out."),
    ),
    responses(
        (status = 200, description = "The whole file.", body = inline(Content), content_type = "application/octet-stream", headers(("X-WOPI-ItemVersion" = String, description = "Its version."))),
        (status = 412, description = "The file is larger than the editor takes."),
        (status = 500, description = "The engine or storage failed."),
        Refusals,
    ),
)]
async fn get_file(State(shared): State<Shared>, Path(id): Path<String>, request: Request) -> Result<Response, Refusal> {
    let sent = request.headers();
    let file = shared.engine(sent, request.uri().query())?.open(id).await?;
    let most = headers::value(sent, headers::MAX_EXPECTED_SIZE).and_then(|v| v.parse().ok()).unwrap_or(u32::MAX.into());
    let size = file.size;
    if size > most {
        return Err(Refusal::TooLarge);
    }
    let mut response = file.response();
    if let Ok(version) = file.version.parse() {
        response.headers_mut().insert(headers::ITEM_VERSION, version);
    }
    response.headers_mut().insert(header::CONTENT_LENGTH, size.into());
    *response.body_mut() = file.content(0, size);
    Ok(response)
}

/// PutFile
///
/// Saves the body as the next version of the file. The editor must hold the file's lock, unless the
/// file is empty and has none. See
/// [Microsoft's page](https://learn.microsoft.com/microsoft-365/cloud-storage-partner-program/rest/files/putfile).
#[utoipa::path(
    post,
    path = "/wopi/files/{id}/contents",
    tag = "WOPI",
    operation_id = "put-file",
    params(
        ("id" = String, Path, description = "The file of the token. The token must allow writing."),
        ("X-WOPI-Override" = Option<String>, Header, description = "`PUT`."),
        ("X-WOPI-Lock" = Option<String>, Header, description = "The lock that the editor holds."),
        ("Content-Length" = i64, Header, description = "The size of the file."),
    ),
    request_body(content = inline(Content), content_type = "application/octet-stream", description = "The whole file."),
    responses(
        (status = 200, description = "Saved.", headers(("X-WOPI-ItemVersion" = String, description = "The new version."))),
        (status = 408, description = "The body stopped arriving."),
        (status = 409, description = "The file has another lock, or none.", headers(("X-WOPI-Lock" = String, description = "The file's lock. Empty if it has none."))),
        (status = 411, description = "No `Content-Length`."),
        (status = 413, description = "There is not enough space left for the file."),
        (status = 415, description = "The body has a content encoding."),
        (status = 501, description = "Another `X-WOPI-Override`."),
        (status = 500, description = "The engine or storage failed."),
        Refusals,
    ),
)]
async fn put_file(State(shared): State<Shared>, Path(id): Path<String>, request: Request) -> Result<Response, Refusal> {
    let sent = request.headers();
    let engine = shared.engine(sent, request.uri().query())?;
    if headers::value(sent, headers::OVERRIDE).is_some_and(|v| v != "PUT") {
        return Err(Refusal::Unsupported);
    }
    let size = upload::size(sent)?;
    let current = engine.lock(&id).await?;
    let base = match &current {
        Some(lock) if headers::value(sent, headers::LOCK).as_ref() == Some(lock) => Some(Base::Lock(lock.clone())),
        Some(_) => None,
        // A new document: somebody made an empty file, and the editor fills it.
        None => Some(engine.info(&id).await?).filter(|f| f.size == 0).map(|f| Base::Version(f.version_id)),
    };
    let Some(base) = base else { return Err(Refusal::Locked(current)) };
    match engine.save(id.clone(), base, size, request.into_body()).await {
        Ok(version) => Ok((StatusCode::OK, [(headers::ITEM_VERSION, version)]).into_response()),
        // The lock changed while the content was on its way.
        Err(Error::Conflict) => Err(Refusal::Locked(engine.lock(&id).await?)),
        Err(e) => Err(e.into()),
    }
}
