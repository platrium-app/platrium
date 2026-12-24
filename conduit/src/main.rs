//! Conduit gives whole files to tools that can't put chunks together, such as curl. It is a client
//! of the engine, on top of the SDK. It keeps nothing: no files, no tokens, no sessions.

mod connection;
mod headers;
mod server;

use std::process::ExitCode;
use std::str::FromStr;
use std::time::Duration;

/// A client that takes or sends nothing for this long is given up on.
const STALLED: Duration = Duration::from_secs(120);

pub struct Settings {
    /// Where the engine is, such as http://localhost:3000.
    engine_url: String,
    port: u16,
    /// Requests at once. More are refused, which bounds the memory.
    max_requests: usize,
    /// Chunks being fetched or stored at once, over all requests.
    max_transfers: usize,
    /// Chunks that each request holds ahead of its client.
    chunks_ahead: usize,
}

fn setting<T: FromStr>(name: &str, default: Option<T>) -> Result<T, String> {
    match std::env::var(name).ok().filter(|v| !v.is_empty()) {
        Some(value) => value.parse().map_err(|_| format!("{name} can't be {value:?}")),
        None => default.ok_or(format!("{name} is not set")),
    }
}

impl Settings {
    fn from_env() -> Result<Self, String> {
        let at_least_one = |name: &str, default: usize| match setting(name, Some(default)) {
            Ok(0) => Err(format!("{name} must be at least 1")),
            other => other,
        };
        Ok(Self {
            engine_url: setting("ENGINE_URL", None)?,
            port: setting("PORT", Some(3100))?,
            max_requests: at_least_one("MAX_REQUESTS", 100)?,
            max_transfers: at_least_one("MAX_TRANSFERS", 32)?,
            chunks_ahead: at_least_one("CHUNKS_AHEAD", 2)?,
        })
    }
}

#[tokio::main]
async fn main() -> ExitCode {
    match run().await {
        Ok(()) => ExitCode::SUCCESS,
        Err(e) => {
            eprintln!("error: {e}");
            ExitCode::FAILURE
        }
    }
}

async fn run() -> Result<(), String> {
    let settings = Settings::from_env()?;
    let app = server::router(&settings).map_err(|e| e.to_string())?;
    // Libraries log addresses and headers when asked for details, and those hold tokens.
    log::set_max_level(log::LevelFilter::Warn);

    let listener = tokio::net::TcpListener::bind(("0.0.0.0", settings.port))
        .await
        .map_err(|e| format!("port {} can't be used: {e}", settings.port))?;
    println!("Conduit listens on port {} for {}", settings.port, settings.engine_url);

    let (stop, mut stopping) = tokio::sync::watch::channel(());
    let server = axum::serve(connection::Impatient { listener, patience: STALLED }, app).with_graceful_shutdown(async move {
        asked_to_stop().await;
        println!("Conduit stops when its transfers are done");
        let _ = stop.send(());
    });
    tokio::select! {
        served = server => served.map_err(|e| e.to_string()),
        _ = async {
            let _ = stopping.changed().await;
            tokio::time::sleep(server::LAST_TRANSFERS).await;
        } => Ok(()),
    }
}

async fn asked_to_stop() {
    use tokio::signal::unix::{SignalKind, signal};
    match signal(SignalKind::terminate()) {
        Ok(mut terminate) => tokio::select! {
            _ = terminate.recv() => {}
            _ = tokio::signal::ctrl_c() => {}
        },
        Err(_) => { let _ = tokio::signal::ctrl_c().await; }
    }
}
