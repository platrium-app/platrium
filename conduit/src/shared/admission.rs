//! Limits how many requests run at once, and logs and reports them.

use std::pin::Pin;
use std::task::{Context, Poll, ready};
use std::time::Instant;

use axum::body::Body;
use axum::extract::{ConnectInfo, Request, State};
use axum::http::{Method, StatusCode, header};
use axum::middleware::Next;
use axum::response::{IntoResponse, Response};
use bytes::Bytes;
use http_body::{Body as HttpBody, Frame, SizeHint};
use tokio::sync::OwnedSemaphorePermit;

use super::Shared;
use super::connection::Peer;
use crate::telemetry::{self, Reported};

/// Every request but `/health` goes through here, since each holds chunks in memory.
pub async fn admit(State(shared): State<Shared>, mut request: Request, next: Next) -> Response {
    let reported = Reported::start(&request);
    let head = request.method() == Method::HEAD;
    say_who_asks(&mut request);
    // The engine goes on with the trace that starts here, and not with one that a client names.
    request.headers_mut().remove(telemetry::TRACEPARENT);
    if let Some(trace) = reported.traceparent() {
        request.headers_mut().insert(telemetry::TRACEPARENT, trace);
    }
    let mut served = Served {
        // Not the query, which may hold a token.
        what: format!("{} {}", request.method(), request.uri().path()),
        status: None,
        bytes: 0,
        length: None,
        failed: false,
        since: Instant::now(),
        reported,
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
    // The answer to HEAD says how long the file is, and has no content.
    served.length = if head { None } else { response.headers().get(header::CONTENT_LENGTH).and_then(|v| v.to_str().ok()?.parse().ok()) };
    response.map(|body| Body::new(Tracked { body, served }))
}

const FORWARDED_FOR: &str = "x-forwarded-for";
const FORWARDED_PROGRAM: &str = "x-forwarded-user-agent";

/// The headers of a request that go on to the engine.
pub const PASSED_ON: [&str; 3] = ["traceparent", FORWARDED_FOR, FORWARDED_PROGRAM];

/// The engine sees only Conduit, so Conduit says who asks and with which program. As every
/// proxy does, it adds the address to those that are named already.
fn say_who_asks(request: &mut Request) {
    let program = request.headers().get(header::USER_AGENT).cloned();
    let peer = request.extensions().get::<ConnectInfo<Peer>>().map(|p| p.0.0.ip().to_string());
    let headers = request.headers_mut();
    headers.remove(FORWARDED_PROGRAM);
    if let Some(program) = program {
        headers.insert(FORWARDED_PROGRAM, program);
    }
    let named = headers.get_all(FORWARDED_FOR).iter().filter_map(|v| v.to_str().ok().map(str::to_string));
    let all = named.chain(peer).collect::<Vec<_>>().join(", ");
    headers.remove(FORWARDED_FOR);
    if let Ok(all) = all.parse() {
        headers.insert(FORWARDED_FOR, all);
    }
}

/// A request until the last byte of its answer is on its way, or its client is gone.
struct Served {
    what: String,
    status: Option<StatusCode>,
    bytes: u64,
    /// How many bytes the answer has, if it says so.
    length: Option<u64>,
    failed: bool,
    since: Instant,
    reported: Reported,
    _permit: Option<OwnedSemaphorePermit>,
}

impl Drop for Served {
    fn drop(&mut self) {
        let status = self.status.map_or("dropped".to_string(), |s| s.as_u16().to_string());
        println!("{} {status} {} bytes {} ms", self.what, self.bytes, self.since.elapsed().as_millis());
        let left = !self.failed && self.length.is_some_and(|l| self.bytes < l);
        let refused = self._permit.is_none();
        self.reported.end(self.status.filter(|_| !left), self.since.elapsed(), self.bytes, self.failed, refused);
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
        match &frame {
            Some(Ok(frame)) => self.served.bytes += frame.data_ref().map_or(0, |d| d.len() as u64),
            Some(Err(_)) => self.served.failed = true,
            None => {}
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

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_engine_hears_who_asks() {
        let mut request = Request::builder()
            .header(FORWARDED_FOR, "198.51.100.1")
            .header(FORWARDED_FOR, "192.0.2.7")
            .header(FORWARDED_PROGRAM, "made up")
            .header(header::USER_AGENT, "curl/8")
            .body(Body::empty())
            .unwrap();
        request.extensions_mut().insert(ConnectInfo(Peer("203.0.113.9:4711".parse().unwrap())));
        say_who_asks(&mut request);
        assert_eq!(request.headers()[FORWARDED_FOR], "198.51.100.1, 192.0.2.7, 203.0.113.9");
        assert_eq!(request.headers()[FORWARDED_PROGRAM], "curl/8");
    }
}
