//! `platrium accounts`

use platrium::accounts::Accounts;

use crate::shared::error::Result;
use crate::shared::output;

pub fn run() -> Result<()> {
    let line = |a: platrium::accounts::Account| format!("{}  {}\n", output::printable(&a.email), a.server);
    output::print(&Accounts::open()?.all()?.into_iter().map(line).collect::<String>())
}
