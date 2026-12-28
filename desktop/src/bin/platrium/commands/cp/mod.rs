//! `platrium cp`

mod download;
mod upload;

use crate::shared::error::{Error, Result};
use crate::shared::output;
use crate::shared::path::on_server;
use crate::shared::server::Server;

pub async fn run(account: Option<&str>, from: &str, to: &str) -> Result<()> {
    match (on_server(from), on_server(to)) {
        (None, Some(to)) => upload::run(&Server::current(account)?, from, to).await,
        (Some(from), None) => download::run(&Server::current(account)?, from, to).await,
        _ => Err(Error::usage("one of the two has to be on the server, and starts with a colon: \":My Drive/Photos\"")),
    }
}

/// Something that wasn't copied, and why.
struct Failure {
    path: String,
    reason: String,
}

/// Reports how a copy went. What arrived stays, whatever happened to the rest.
fn report(copied: usize, failures: &[Failure]) -> Result<()> {
    for failure in failures {
        output::note(&format!("{}: {}", failure.path, failure.reason));
    }
    if failures.is_empty() {
        output::tell(&format!("{} copied", output::files(copied)));
        return Ok(());
    }
    Err(Error::new(format!("{} copied, {} not", output::files(copied), failures.len())))
}
