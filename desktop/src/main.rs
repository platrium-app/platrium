//! Platrium for Linux and Windows. It needs no screen.

mod accounts;
mod signin;

use std::io::{IsTerminal, stdin};

use anyhow::{Result, bail};
use clap::{Parser, Subcommand};
use platrium_sdk::client::PlatriumClient;
use platrium_sdk::errors::PlatriumError;

use accounts::{Account, Accounts};

#[derive(Parser)]
#[command(name = "platrium", about = "Your files in Platrium, on this computer")]
struct Args {
    #[command(subcommand)]
    command: Command,
}

#[derive(Subcommand)]
enum Command {
    /// Sign in to a server, in the browser
    Login {
        /// Its address, such as https://files.example.org
        server: String,
        /// Read an app token instead, for computers without a browser
        #[arg(long)]
        token: bool,
        /// Print the address of the sign-in page and don't open it
        #[arg(long, conflicts_with = "token")]
        no_browser: bool,
    },
    /// Sign out, which also ends the token on the server
    Logout {
        /// Whom to sign out, if there are several accounts
        email: Option<String>,
        /// Only on this server
        #[arg(long)]
        server: Option<String>,
    },
    /// List who is signed in
    Accounts,
}

#[tokio::main]
async fn main() -> Result<()> {
    let accounts = Accounts::open()?;
    match Args::parse().command {
        Command::Login { server, token, no_browser } => login(&accounts, &server, token, no_browser).await,
        Command::Logout { email, server } => logout(&accounts, email, server).await,
        Command::Accounts => {
            for account in accounts.all()? {
                println!("{}  {}", account.email, account.server);
            }
            Ok(())
        }
    }
}

async fn login(accounts: &Accounts, server: &str, by_token: bool, no_browser: bool) -> Result<()> {
    let server = signin::server_address(server)?;
    if signin::is_open_to_others(&server) {
        eprintln!("This address is not encrypted, so others on the network can read the token.");
    }
    let token = if by_token { read_token(&server)? } else { signin::in_browser(&server, !no_browser).await? };
    let me = match client(&server, &token)?.auth().me().await {
        Err(PlatriumError::Unauthorized(_)) => bail!("{server} doesn't accept the token"),
        me => me?,
    };
    println!("Signed in to {server} as {}", me.email);
    let replaced = accounts.add(Account { server, user_id: me.user_id, email: me.email, token: token.clone() })?;
    if let Some(old) = replaced.filter(|old| old.token != token) {
        end_token(&old).await;
    }
    Ok(())
}

async fn logout(accounts: &Accounts, email: Option<String>, server: Option<String>) -> Result<()> {
    let server = server.as_deref().map(signin::server_address).transpose()?;
    let mut meant = accounts.all()?;
    meant.retain(|a| email.as_ref().is_none_or(|e| *e == a.email) && server.as_ref().is_none_or(|s| *s == a.server));
    let account = match meant.len() {
        0 => bail!("there is no such account, \"platrium accounts\" lists them"),
        1 => meant.remove(0),
        _ => bail!("several accounts are signed in, say which one: platrium logout EMAIL --server SERVER"),
    };
    accounts.remove(&account)?;
    end_token(&account).await;
    println!("Signed out {} on {}", account.email, account.server);
    Ok(())
}

fn client(server: &str, token: &str) -> Result<PlatriumClient> {
    Ok(PlatriumClient::with_token(&format!("{server}/api"), token)?)
}

/// Makes the token of an account that is gone from here useless everywhere.
async fn end_token(account: &Account) {
    let end = async {
        let auth = client(&account.server, &account.token)?.auth();
        match auth.list_clients().await {
            Err(PlatriumError::Unauthorized(_)) => {} // It has ended already.
            clients => {
                if let Some(this) = clients?.into_iter().find(|c| c.current) {
                    auth.revoke_client(this.id).await?;
                }
            }
        }
        anyhow::Ok(())
    };
    if let Err(e) = end.await {
        eprintln!("The old token still works, remove it at {}/settings/devices: {e}", account.server);
    }
}

/// Not an argument, which would end up in the history of the shell.
fn read_token(server: &str) -> Result<String> {
    let token = if stdin().is_terminal() {
        eprintln!("Create an app token at {server}/settings/devices and paste it here. It stays hidden.");
        rpassword::prompt_password("Token: ")?
    } else {
        let mut line = String::new();
        stdin().read_line(&mut line)?;
        line
    };
    match token.trim() {
        "" => bail!("no token was given"),
        token => Ok(token.into()),
    }
}
