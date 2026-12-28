//! `platrium logout`

use platrium::accounts::Accounts;

use crate::shared::error::Result;
use crate::shared::output;

pub async fn run(chosen: Option<&str>) -> Result<()> {
    let accounts = Accounts::open()?;
    if accounts.all()?.is_empty() {
        output::tell("Not signed in");
        return Ok(());
    }
    let account = accounts.choose(chosen)?;
    accounts.remove(&account)?;
    account.end_token().await?;
    output::tell("Signed out");
    Ok(())
}
