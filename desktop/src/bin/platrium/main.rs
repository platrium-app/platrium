//! `platrium`, the command line tool for scripts, servers and machines without a screen.

mod args;
mod commands;
mod shared;

#[tokio::main]
async fn main() -> std::process::ExitCode {
    args::run().await
}
