//! Reading a file.

use std::future::Future;
use std::pin::Pin;
use std::task::{Context, Poll, ready};

use axum::body::Body;
use axum::http::{HeaderValue, header};
use axum::response::Response;
use bytes::Bytes;
use futures::{Stream, StreamExt};
use platrium_sdk::client::files::{DownloadDestination, DownloadSession};
use percent_encoding::{AsciiSet, NON_ALPHANUMERIC, utf8_percent_encode};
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
    /// An answer without the content. Files come from anyone, so a browser must save them and not
    /// run them.
    pub fn response(&self) -> Response {
        let mut response = Response::new(Body::empty());
        let h = response.headers_mut();
        h.insert(header::CONTENT_DISPOSITION, content_disposition(&self.name));
        h.insert(header::CONTENT_SECURITY_POLICY, HeaderValue::from_static("sandbox"));
        h.insert(header::X_CONTENT_TYPE_OPTIONS, HeaderValue::from_static("nosniff"));
        h.insert(header::CONTENT_TYPE, self.mime_type.parse().unwrap_or(HeaderValue::from_static("application/octet-stream")));
        h.insert(header::REFERRER_POLICY, HeaderValue::from_static("no-referrer"));
        h.insert(header::CACHE_CONTROL, HeaderValue::from_static("private, no-cache"));
        response
    }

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

/// Makes a browser save the file under its name and never show it.
fn content_disposition(name: &str) -> HeaderValue {
    // What RFC 8187 allows as it is.
    const ENCODED: &AsciiSet = &NON_ALPHANUMERIC.remove(b'-').remove(b'.').remove(b'_').remove(b'~');
    let plain: String = name.chars().map(|c| if matches!(c, ' '..='~') && !matches!(c, '"' | '\\' | '%') { c } else { '_' }).collect();
    let value = format!("attachment; filename=\"{plain}\"; filename*=UTF-8''{}", utf8_percent_encode(name, ENCODED));
    HeaderValue::from_str(&value).unwrap_or(HeaderValue::from_static("attachment"))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn names_survive_and_cannot_add_headers() {
        let d = |name: &str| content_disposition(name).to_str().unwrap().to_string();
        assert_eq!(d("a b.txt"), "attachment; filename=\"a b.txt\"; filename*=UTF-8''a%20b.txt");
        assert_eq!(d("é\"\r\n;.txt"), "attachment; filename=\"____;.txt\"; filename*=UTF-8''%C3%A9%22%0D%0A%3B.txt");
    }
}
