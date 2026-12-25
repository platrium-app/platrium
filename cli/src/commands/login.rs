//! `platrium login`

use std::io::{IsTerminal, stdin};

use crate::shared::account::{Account, server_address, setting};
use crate::shared::error::{Error, Result};
use crate::shared::output;
use crate::shared::server::Server;

pub async fn run(server: &str) -> Result<()> {
    let server = server_address(server)?;
    if is_open_to_others(&server) {
        output::note("this address is not encrypted, so others on the network can read the token");
    }
    let account = Account { token: read_token(&server)?, server };
    let email = Server::new(account.clone())?.email().await?;
    account.save()?;
    output::tell(&format!("Signed in to {} as {email}", account.server));
    Ok(())
}

/// Whether the token crosses a network in the clear.
fn is_open_to_others(server: &str) -> bool {
    let url = reqwest::Url::parse(server).ok();
    url.is_some_and(|u| u.scheme() == "http" && !matches!(u.host_str(), Some("localhost" | "127.0.0.1" | "[::1]")))
}

/// Not an argument, which would end up in the history of the shell.
fn read_token(server: &str) -> Result<String> {
    let token = if let Some(token) = setting("PLATRIUM_TOKEN") {
        token
    } else if stdin().is_terminal() {
        eprintln!("Create an app token at {server}/settings/devices and paste it here. It stays hidden.");
        rpassword::prompt_password("Token: ").map_err(Error::new)?
    } else {
        let mut line = String::new();
        stdin().read_line(&mut line).map_err(Error::new)?;
        line
    };
    match token.trim() {
        "" => Err(Error::usage("no token was given")),
        token => Ok(token.into()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_a_network_can_listen() {
        assert!(is_open_to_others("http://files.example.org"));
        for server in ["https://files.example.org", "http://localhost:3000", "http://127.0.0.1", "http://[::1]:3000"] {
            assert!(!is_open_to_others(server), "{server}");
        }
    }
}
