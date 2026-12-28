//! What can be typed, and which command it starts.

use std::process::ExitCode;

use clap::{Parser, Subcommand};
use tokio::signal::unix::{SignalKind, signal};

use crate::commands::{cp, login, logout, ls, share};
use crate::shared::error::Result;

#[derive(Parser)]
#[command(name = "platrium", version, about = "Files on a Platrium server, from the command line")]
#[command(after_help = "A path on the server starts with a colon and a drive: \":Team/Reports/q4.pdf\"")]
struct Args {
    #[command(subcommand)]
    command: Command,
}

#[derive(Subcommand)]
enum Command {
    /// Sign in with an app token
    ///
    /// The token is read from PLATRIUM_TOKEN, from standard input, or from a prompt.
    Login {
        /// The address of the server, such as https://files.example.org
        server: String,
    },
    /// Sign out and end the token
    Logout,
    /// List the drives, or what is in a folder
    Ls {
        /// A path on the server, with or without the colon
        path: Option<String>,
        /// Print JSON
        #[arg(long)]
        json: bool,
    },
    /// Copy a file or folder to or from the server
    ///
    /// A file that exists on the server gets a new version. One that exists here is never replaced.
    Cp {
        /// What to copy
        from: String,
        /// Where to: a folder to copy into, or a new name
        to: String,
    },
    /// Print the link to a file or folder
    Share {
        /// A path on the server
        path: String,
        /// Let anyone with the link view it
        #[arg(long)]
        public: bool,
    },
}

pub async fn run() -> ExitCode {
    let args = Args::parse();
    let result = tokio::select! {
        // First the command, so that Ctrl+C still ends the program by itself while `login` reads.
        biased;
        result = start(args.command) => result,
        // Leaving this way drops the command, which removes what it had only half written.
        code = interrupted() => return ExitCode::from(code),
    };
    match result {
        Ok(()) => ExitCode::SUCCESS,
        Err(e) => {
            eprintln!("platrium: {e}");
            ExitCode::from(e.exit)
        }
    }
}

async fn start(command: Command) -> Result<()> {
    match command {
        Command::Login { server } => login::run(&server).await,
        Command::Logout => logout::run().await,
        Command::Ls { path, json } => ls::run(path.as_deref(), json).await,
        Command::Cp { from, to } => cp::run(&from, &to).await,
        Command::Share { path, public } => share::run(&path, public).await,
    }
}

/// Waits for Ctrl+C or a request to stop, and returns the exit code that shells use for it.
async fn interrupted() -> u8 {
    let (Ok(mut interrupt), Ok(mut terminate)) = (signal(SignalKind::interrupt()), signal(SignalKind::terminate())) else {
        return std::future::pending().await;
    };
    tokio::select! {
        _ = interrupt.recv() => 130,
        _ = terminate.recv() => 143,
    }
}
