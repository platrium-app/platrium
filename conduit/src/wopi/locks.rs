//! What an editor does with the lock of a file. The engine keeps it.

use axum::http::{HeaderMap, StatusCode};
use axum::response::{IntoResponse, Response};

use super::headers::{self, Refusal};
use crate::shared::Engine;

pub async fn change(engine: &Engine, id: String, sent: &HeaderMap) -> Result<Response, Refusal> {
    let lock = || headers::value(sent, headers::LOCK).ok_or(Refusal::NoLock);
    match headers::value(sent, headers::OVERRIDE).as_deref() {
        Some("LOCK") => {
            let replaces = headers::value(sent, headers::OLD_LOCK);
            engine.take_lock(id.clone(), lock()?, replaces, headers::editor(sent)).await?;
        }
        Some("REFRESH_LOCK") => {
            let lock = lock()?;
            engine.take_lock(id, lock.clone(), Some(lock), None).await?;
            return Ok(StatusCode::OK.into_response());
        }
        Some("UNLOCK") => engine.release_lock(&id, &lock()?).await?,
        Some("GET_LOCK") => return Ok(headers::held(engine.lock(&id).await?).into_response()),
        _ => return Err(Refusal::Unsupported),
    }
    // The lock has changed by now, and the version is optional.
    Ok(match engine.info(&id).await {
        Ok(file) => [(headers::ITEM_VERSION, file.version_id)].into_response(),
        Err(_) => StatusCode::OK.into_response(),
    })
}
