//! What `platrium-agent` is doing, and starting it.

use std::fs::{self, File};
use std::path::PathBuf;
use std::process::{Command, Stdio};
use std::time::Duration;

use anyhow::{Context, Result, bail};
use platrium::{accounts, kept, status};
use serde::Serialize;
use tauri::State;

use crate::session::Current;

#[derive(Serialize)]
pub struct Agent {
    /// Whether there is an agent for this system.
    exists: bool,
    /// Nothing if it isn't running.
    status: Option<status::Status>,
    /// The items that the user of this window wants to have on this computer.
    kept: Vec<String>,
}

#[tauri::command(async)]
pub fn status(session: State<'_, Current>) -> Agent {
    let kept = session.get().ok().and_then(|session| kept::read(&session.account.key()).ok());
    Agent { exists: cfg!(any(target_os = "linux", windows)), status: status::read(), kept: kept.unwrap_or_default() }
}

/// It goes on when this program ends.
#[tauri::command]
pub async fn start_agent() -> Result<(), String> {
    start().await.map_err(|e| format!("{e:#}"))
}

async fn start() -> Result<()> {
    let state = accounts::state_folder()?;
    accounts::create_private(&state)?;
    let log = state.join("agent.log");
    let mut command = Command::new(program()?);
    command.stdin(Stdio::null()).stdout(Stdio::null()).stderr(File::create(&log)?);
    #[cfg(unix)]
    std::os::unix::process::CommandExt::process_group(&mut command, 0);
    // Without a window for what it prints.
    #[cfg(windows)]
    std::os::windows::process::CommandExt::creation_flags(&mut command, 0x0800_0000 /* CREATE_NO_WINDOW */);
    let mut agent = command.spawn().context("platrium-agent can't be started")?;
    for _ in 0..50 {
        tokio::time::sleep(Duration::from_millis(100)).await;
        if agent.try_wait()?.is_some() {
            let said = fs::read_to_string(&log)?;
            bail!("{}", said.trim().trim_start_matches("Error: "));
        }
        if status::read().is_some() {
            break;
        }
    }
    // Whoever started a program has to ask how it ended.
    std::thread::spawn(move || agent.wait());
    Ok(())
}

/// Next to this program, or wherever the system finds it.
fn program() -> Result<PathBuf> {
    let next = std::env::current_exe()?.with_file_name(format!("platrium-agent{}", std::env::consts::EXE_SUFFIX));
    Ok(if next.exists() { next } else { "platrium-agent".into() })
}
