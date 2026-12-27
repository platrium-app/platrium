//! What every part of Conduit uses, and the only code that calls the SDK. It knows none of the
//! parts. Every request gets a client of its own for the token it came with, and everything about
//! it is gone when it ends.

pub mod admission;
pub mod connection;
pub mod download;
pub mod error;
pub mod lock;
pub mod openapi;
pub mod token;
pub mod upload;

use std::sync::Arc;
use std::time::Duration;

use axum::http::HeaderMap;
use platrium_sdk::client::files::Api;
use platrium_sdk::client::{Limits, PlatriumClient};
use tokio::sync::Semaphore;

use crate::settings::Settings;
use crate::telemetry::TRACEPARENT;
use error::Error;

/// A client that takes or sends nothing for this long is given up on.
pub const STALLED: Duration = Duration::from_secs(120);

#[derive(Clone)]
pub struct Shared {
    client: PlatriumClient,
    requests: Arc<Semaphore>,
}

impl Shared {
    pub fn new(settings: &Settings) -> Result<Self, String> {
        let limits = Limits {
            transfers: settings.max_transfers,
            download_window: settings.chunks_ahead,
            upload_window: settings.chunks_ahead,
            ..Limits::default()
        };
        let engine = format!("{}/api", settings.engine_url.trim_end_matches('/'));
        Ok(Self {
            client: PlatriumClient::with_limits(&engine, limits).map_err(|e| e.to_string())?,
            requests: Arc::new(Semaphore::new(settings.max_requests)),
        })
    }

    /// The engine, as whoever sent the request, on the one file of their token.
    pub fn engine(&self, headers: &HeaderMap, query: Option<&str>) -> Result<Engine, Error> {
        let token = token::file_token(headers, query).ok_or(Error::Unauthorized)?;
        // It is the one of this request here, see `admission`.
        let trace = headers.get(TRACEPARENT).and_then(|v| v.to_str().ok());
        let client = self.client.for_token(&token, trace).map_err(|_| Error::Unauthorized)?;
        Ok(Engine(client.files()))
    }
}

pub struct Engine(Api);
