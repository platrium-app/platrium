//! `platrium-agent` shows the files of everybody who is signed in as a folder on this computer. It
//! runs in the background and needs no screen.

#[cfg(any(target_os = "linux", windows))]
mod agent;
#[cfg(windows)]
mod explorers;
#[cfg(target_os = "linux")]
mod fuse;

#[cfg(any(target_os = "linux", windows))]
#[tokio::main]
async fn main() -> anyhow::Result<()> {
    agent::run(clap::Parser::parse()).await
}

#[cfg(not(any(target_os = "linux", windows)))]
fn main() -> std::process::ExitCode {
    eprintln!("platrium-agent only runs on Linux and Windows");
    std::process::ExitCode::FAILURE
}
