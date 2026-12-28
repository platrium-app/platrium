//! `platrium login`

use std::io::{IsTerminal, stdin};

use platrium::accounts::{Account, Accounts};
use platrium::signin;
use platrium_sdk::client::PlatriumClient;

use crate::shared::error::{Error, Result};
use crate::shared::output;

pub async fn run(server: &str, by_token: bool, no_browser: bool) -> Result<()> {
    let server = signin::server_address(server).map_err(Error::usage)?;
    if signin::is_open_to_others(&server) {
        output::note("this address is not encrypted, so others on the network can read the token");
    }
    let token = if by_token {
        read_token(&server)?
    } else {
        let show = |page: &str| eprintln!("Sign in at this address:\n\n{page}\n");
        signin::in_browser(&server, !no_browser, show).await?
    };
    let client = PlatriumClient::with_token(&format!("{server}/api"), &token).map_err(|_| Error::usage("that is not a token"))?;
    let me = client.auth().me().await?;
    let replaced = Accounts::open()?.add(Account { server, user_id: me.user_id, email: me.email.clone(), token: token.clone() })?;
    if let Some(old) = replaced.filter(|old| old.token != token)
        && let Err(e) = old.end_token().await
    {
        output::note(&e.to_string());
    }
    output::tell(&format!("Signed in as {}", me.email));
    Ok(())
}

/// Not an argument, which would end up in the history of the shell.
fn read_token(server: &str) -> Result<String> {
    let token = if stdin().is_terminal() {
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
