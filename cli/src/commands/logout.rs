//! `platrium logout`

use crate::shared::account::Account;
use crate::shared::error::{Error, Result};
use crate::shared::output;
use crate::shared::server::Server;

pub async fn run() -> Result<()> {
    let Some(account) = Account::saved()? else {
        output::tell("Not signed in");
        return Ok(());
    };
    let page = format!("{}/settings/devices", account.server);
    let ended = Server::new(account)?.end_token().await;
    Account::forget()?;
    ended.map_err(|e| Error::new(format!("signed out here, but the token still works until you remove it at {page}: {e}")))?;
    output::tell("Signed out");
    Ok(())
}
