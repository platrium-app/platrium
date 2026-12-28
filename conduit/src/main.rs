//! Conduit gives whole files to tools that can't put chunks together, such as curl, and to
//! editors that speak WOPI. It is a client of the engine, on top of the SDK. It keeps nothing: no
//! files, no tokens, no sessions.

mod filetransfer;
mod router;
mod settings;
mod shared;
mod telemetry;
mod wopi;

use std::process::ExitCode;
use std::time::Duration;

use settings::Settings;
use shared::{STALLED, connection::{Impatient, Peer}};

/// How long requests may go on after Conduit was asked to stop.
const LAST_TRANSFERS: Duration = Duration::from_secs(30);

#[tokio::main]
async fn main() -> ExitCode {
    if std::env::args().nth(1).as_deref() == Some("openapi") {
        print!("{}", router::openapi());
        return ExitCode::SUCCESS;
    }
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
    let app = router::router(&settings)?;
    let telemetry = telemetry::start()?;
    // Libraries log addresses and headers when asked for details, and those hold tokens.
    log::set_max_level(log::LevelFilter::Warn);

    let listener = tokio::net::TcpListener::bind(("0.0.0.0", settings.port))
        .await
        .map_err(|e| format!("port {} can't be used: {e}", settings.port))?;
    println!("Conduit listens on port {} for {}", settings.port, settings.engine_url);

    let (stop, mut stopping) = tokio::sync::watch::channel(());
    let server = axum::serve(Impatient { listener, patience: STALLED }, app.into_make_service_with_connect_info::<Peer>()).with_graceful_shutdown(async move {
        asked_to_stop().await;
        println!("Conduit stops when its transfers are done");
        let _ = stop.send(());
    });
    let served = tokio::select! {
        served = server => served.map_err(|e| e.to_string()),
        _ = async {
            let _ = stopping.changed().await;
            tokio::time::sleep(LAST_TRANSFERS).await;
        } => Ok(()),
    };
    telemetry.stop().await;
    served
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
