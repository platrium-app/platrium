//! `platrium share`

use crate::shared::error::{Error, Result};
use crate::shared::output;
use crate::shared::path;
use crate::shared::server::Server;

pub async fn run(path: &str, public: bool) -> Result<()> {
    let server = Server::current()?;
    let item = path::find_item(&server, path::on_server(path).unwrap_or(path)).await?;
    if public {
        let (level, role) = server.general_access(&item).await?;
        if needs_change(&level, role.as_deref())? {
            server.let_anyone_view(&item).await?;
        }
    }
    output::print(&format!("{}\n", server.link(&item)))
}

/// An item has one general access, so a new one must not take anything from those who have it.
fn needs_change(level: &str, role: Option<&str>) -> Result<bool> {
    match (level, role) {
        ("PUBLIC", _) => Ok(false),
        ("RESTRICTED", _) | (_, Some("VIEWER")) => Ok(true),
        _ => Err(Error::new("everyone in the organization can do more than view this, and would lose that. Share it in the web app instead")),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn nobody_loses_access() {
        assert!(needs_change("RESTRICTED", None).unwrap());
        assert!(needs_change("TENANT", Some("VIEWER")).unwrap());
        assert!(!needs_change("PUBLIC", Some("FULL_EDITOR")).unwrap());
        assert!(needs_change("TENANT", Some("FULL_EDITOR")).is_err());
    }
}
