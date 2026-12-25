//! Limits how many requests run at once, and logs them.

use std::pin::Pin;
use std::task::{Context, Poll, ready};
use std::time::Instant;

use axum::body::Body;
use axum::extract::{Request, State};
use axum::http::{StatusCode, header};
use axum::middleware::Next;
use axum::response::{IntoResponse, Response};
use bytes::Bytes;
use http_body::{Body as HttpBody, Frame, SizeHint};
use tokio::sync::OwnedSemaphorePermit;

use super::Shared;

/// Every request but `/health` goes through here, since each holds chunks in memory.
pub async fn admit(State(shared): State<Shared>, request: Request, next: Next) -> Response {
    let mut served = Served {
        // Not the query, which may hold a token.
        what: format!("{} {}", request.method(), request.uri().path()),
        status: None,
        bytes: 0,
        since: Instant::now(),
        _permit: None,
    };
    let response = match shared.requests.try_acquire_owned() {
        Ok(permit) => {
            served._permit = Some(permit);
            next.run(request).await
        }
        Err(_) => (StatusCode::SERVICE_UNAVAILABLE, [(header::RETRY_AFTER, "5")], "too many transfers, try again soon\n").into_response(),
    };
    served.status = Some(response.status());
    response.map(|body| Body::new(Tracked { body, served }))
}

/// A request until the last byte of its answer is on its way, or its client is gone.
struct Served {
    what: String,
    status: Option<StatusCode>,
    bytes: u64,
    since: Instant,
    _permit: Option<OwnedSemaphorePermit>,
}

impl Drop for Served {
    fn drop(&mut self) {
        let status = self.status.map_or("dropped".to_string(), |s| s.as_u16().to_string());
        println!("{} {status} {} bytes {} ms", self.what, self.bytes, self.since.elapsed().as_millis());
    }
}

struct Tracked {
    body: Body,
    served: Served,
}

impl HttpBody for Tracked {
    type Data = Bytes;
    type Error = axum::Error;

    fn poll_frame(mut self: Pin<&mut Self>, cx: &mut Context<'_>) -> Poll<Option<Result<Frame<Bytes>, axum::Error>>> {
        let frame = ready!(Pin::new(&mut self.body).poll_frame(cx));
        if let Some(Ok(frame)) = &frame {
            self.served.bytes += frame.data_ref().map_or(0, |d| d.len() as u64);
        }
        Poll::Ready(frame)
    }

    fn is_end_stream(&self) -> bool {
        self.body.is_end_stream()
    }

    fn size_hint(&self) -> SizeHint {
        self.body.size_hint()
    }
}
