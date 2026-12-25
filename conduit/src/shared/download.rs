//! Reading a file.

use std::future::Future;
use std::pin::Pin;
use std::task::{Context, Poll, ready};

use axum::body::Body;
use bytes::Bytes;
use futures::{Stream, StreamExt};
use platrium_sdk::client::files::{DownloadDestination, DownloadSession};
use platrium_sdk::errors::PlatriumError;
use tokio::task::JoinHandle;

use super::Engine;
use super::error::Error;

/// How much of a file is given to the connection at a time.
const PIECE: usize = 64 * 1024;

/// The current version of a file, ready to be read.
pub struct File {
    pub name: String,
    pub size: u64,
    pub mime_type: String,
    pub version: String,
    session: DownloadSession,
}

impl Engine {
    pub async fn open(&self, id: String) -> Result<File, Error> {
        let session = self.0.create_download_session(id, None).await?;
        Ok(File {
            name: session.file_name(),
            size: session.file_size(),
            mime_type: session.mime_type(),
            version: session.version_id(),
            session,
        })
    }
}

impl File {
    /// `length` bytes of it, from `from` on.
    pub fn content(self, from: u64, length: u64) -> Body {
        if length == 0 {
            return Body::empty();
        }
        let (destination, content) = DownloadDestination::stream();
        let task = tokio::spawn(async move { self.session.stream_range_to(&destination, from, from + length - 1).await });
        Body::from_stream(Download { content, piece: Bytes::new(), task, over: false })
    }
}

/// The content of a file on its way out. Dropping it stops the download.
struct Download<S> {
    content: S,
    piece: Bytes,
    task: JoinHandle<Result<(), PlatriumError>>,
    over: bool,
}

impl<S: Stream<Item = Bytes> + Unpin> Stream for Download<S> {
    type Item = Result<Bytes, &'static str>;

    fn poll_next(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<Option<Self::Item>> {
        if self.over {
            return Poll::Ready(None);
        }
        if self.piece.is_empty() {
            match ready!(self.content.poll_next_unpin(cx)) {
                Some(chunk) => self.piece = chunk,
                None => {
                    // An error here cuts the connection, so the client knows that something is missing.
                    let result = ready!(Pin::new(&mut self.task).poll(cx));
                    self.over = true;
                    return Poll::Ready(match result {
                        Ok(Ok(())) => None,
                        Ok(Err(e)) => {
                            eprintln!("error: {e}");
                            Some(Err("the download failed"))
                        }
                        Err(_) => Some(Err("the download stopped")),
                    });
                }
            }
        }
        let n = self.piece.len().min(PIECE);
        Poll::Ready(Some(Ok(self.piece.split_to(n))))
    }
}

impl<S> Drop for Download<S> {
    fn drop(&mut self) {
        self.task.abort();
    }
}
