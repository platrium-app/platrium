//! `platrium`, for quick work with files from a terminal or a script. It talks to the server itself.

mod args;
mod commands;
mod shared;

#[tokio::main]
async fn main() -> std::process::ExitCode {
    args::run().await
}
