//! Saving a file.

use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};

use axum::body::Body;
use axum::http::{HeaderMap, header};
use bytes::Bytes;
use futures::{Stream, StreamExt};
use platrium_sdk::client::files::UploadSource;

use super::error::Error;
use super::{Engine, STALLED};

/// What a save does to the version that is there.
pub enum Base {
    /// The new content was made from this one. If another is current, nothing is saved.
    Version(String),
    /// Nobody knows. Whatever is current is replaced.
    Unknown,
}

/// How long the body of a request is, if the client says so.
pub fn length(headers: &HeaderMap) -> Option<u64> {
    headers.get(header::CONTENT_LENGTH)?.to_str().ok()?.parse().ok()
}

impl Engine {
    /// Saves `size` bytes as the next version of a file, and returns that version's ID.
    pub async fn save(&self, id: String, base: Base, size: u64, content: Body) -> Result<String, Error> {
        let cut_short = Arc::new(AtomicBool::new(false));
        let source = UploadSource::from_stream(String::new(), size, received(content, cut_short.clone()));
        let saved = match base {
            Base::Version(version) => self.0.upload_version(id, version, &source, None).await,
            Base::Unknown => self.0.overwrite(id, &source, None, None).await,
        };
        match saved {
            Ok(saved) => Ok(saved.version_id),
            Err(_) if cut_short.load(Ordering::Relaxed) => Err(Error::CutShort),
            Err(e) => Err(e.into()),
        }
    }
}

/// What the client sends. A client that sends nothing for a while is given up on.
fn received(body: Body, cut_short: Arc<AtomicBool>) -> impl Stream<Item = Result<Bytes, &'static str>> + Send + 'static {
    futures::stream::unfold(Some(body.into_data_stream()), move |body| {
        let cut_short = cut_short.clone();
        async move {
            let mut body = body?;
            let problem = match tokio::time::timeout(STALLED, body.next()).await {
                Ok(None) => return None,
                Ok(Some(Ok(bytes))) => return Some((Ok(bytes), Some(body))),
                Ok(Some(Err(_))) => "the client stopped sending",
                Err(_) => "the client sent nothing for too long",
            };
            cut_short.store(true, Ordering::Relaxed);
            Some((Err(problem), None))
        }
    })
}
