//! `platrium-agent` shows the files of everybody who is signed in as a folder on this computer. It
//! runs in the background and needs no screen.

#[cfg(target_os = "linux")]
mod agent;
#[cfg(target_os = "linux")]
mod fuse;

#[cfg(target_os = "linux")]
#[tokio::main]
async fn main() -> anyhow::Result<()> {
    agent::run(clap::Parser::parse()).await
}

#[cfg(not(target_os = "linux"))]
fn main() -> std::process::ExitCode {
    eprintln!("platrium-agent only runs on Linux");
    std::process::ExitCode::FAILURE
}
