//! What can be typed, and which command it starts.

use std::process::ExitCode;

use clap::{Parser, Subcommand};
use crate::commands::{accounts, cp, login, logout, ls, share};
use crate::shared::error::Result;
use crate::shared::server::Server;

#[derive(Parser)]
#[command(name = "platrium", version, about = "Files on a Platrium server, from the command line")]
#[command(after_help = "A path on the server starts with a colon and a drive: \":Team/Reports/q4.pdf\"")]
struct Args {
    /// Whose files, if several accounts are signed in: an email address, or email@server
    #[arg(long, global = true, env = "PLATRIUM_ACCOUNT")]
    account: Option<String>,
    #[command(subcommand)]
    command: Command,
}

#[derive(Subcommand)]
enum Command {
    /// Sign in to a server, in the browser
    Login {
        /// The address of the server, such as https://files.example.org
        server: String,
        /// Read an app token from standard input or a prompt instead, for computers without a browser
        #[arg(long)]
        token: bool,
        /// Print the address of the sign-in page and don't open it
        #[arg(long, conflicts_with = "token")]
        no_browser: bool,
    },
    /// Sign out and end the token
    Logout,
    /// List who is signed in
    Accounts,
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
        result = start(args) => result,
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

async fn start(args: Args) -> Result<()> {
    let account = args.account.as_deref();
    match args.command {
        Command::Login { server, token, no_browser } => login::run(&server, token, no_browser).await,
        Command::Logout => logout::run(account).await,
        Command::Accounts => accounts::run(),
        Command::Ls { path, json } => ls::run(&Server::current(account)?, path.as_deref(), json).await,
        Command::Cp { from, to } => cp::run(account, &from, &to).await,
        Command::Share { path, public } => share::run(&Server::current(account)?, &path, public).await,
    }
}

/// Waits for Ctrl+C or a request to stop, and returns the exit code that shells use for it.
#[cfg(unix)]
async fn interrupted() -> u8 {
    use tokio::signal::unix::{SignalKind, signal};
    let (Ok(mut interrupt), Ok(mut terminate)) = (signal(SignalKind::interrupt()), signal(SignalKind::terminate())) else {
        return std::future::pending().await;
    };
    tokio::select! {
        _ = interrupt.recv() => 130,
        _ = terminate.recv() => 143,
    }
}

#[cfg(windows)]
async fn interrupted() -> u8 {
    match tokio::signal::ctrl_c().await {
        Ok(()) => 130,
        Err(_) => std::future::pending().await,
    }
}
