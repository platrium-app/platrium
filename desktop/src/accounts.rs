//! Who is signed in on this computer, and their tokens.

use std::fs;
use std::io::{ErrorKind, Write};
use std::path::{Path, PathBuf};

use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};

/// It can't be printed with `{:?}`, because of the token.
#[derive(Clone, PartialEq, Serialize, Deserialize)]
pub struct Account {
    /// Without a path, such as https://files.example.org
    pub server: String,
    pub user_id: String,
    pub email: String,
    pub token: String,
}

impl Account {
    fn is_same(&self, other: &Self) -> bool {
        (&self.server, &self.user_id) == (&other.server, &other.user_id)
    }
}

/// A file that only the user can read.
pub struct Accounts {
    file: PathBuf,
}

impl Accounts {
    pub fn open() -> Result<Self> {
        Ok(Self { file: config_folder()?.join("accounts.json") })
    }

    pub fn all(&self) -> Result<Vec<Account>> {
        let content = match fs::read(&self.file) {
            Err(e) if e.kind() == ErrorKind::NotFound => return Ok(Vec::new()),
            content => content.with_context(|| format!("{} can't be read", self.file.display()))?,
        };
        serde_json::from_slice(&content).with_context(|| format!("{} is damaged", self.file.display()))
    }

    /// Returns the account it replaces, if this user was signed in already.
    pub fn add(&self, account: Account) -> Result<Option<Account>> {
        let mut all = self.all()?;
        let replaced = match all.iter_mut().find(|a| a.is_same(&account)) {
            Some(old) => Some(std::mem::replace(old, account)),
            None => {
                all.push(account);
                None
            }
        };
        self.write(&all)?;
        Ok(replaced)
    }

    pub fn remove(&self, account: &Account) -> Result<()> {
        let mut all = self.all()?;
        all.retain(|a| !a.is_same(account));
        self.write(&all)
    }

    fn write(&self, all: &[Account]) -> Result<()> {
        let write = || -> Result<()> {
            let folder = self.file.parent().context("it is in no folder")?;
            create_private(folder)?;
            // Private from the start, and never half written.
            let mut new = tempfile::NamedTempFile::new_in(folder)?;
            new.write_all(&serde_json::to_vec_pretty(all)?)?;
            new.as_file().sync_all()?;
            new.persist(&self.file)?;
            Ok(())
        };
        write().with_context(|| format!("{} can't be written", self.file.display()))
    }
}

fn create_private(folder: &Path) -> std::io::Result<()> {
    let mut builder = fs::DirBuilder::new();
    #[cfg(unix)]
    std::os::unix::fs::DirBuilderExt::mode(&mut builder, 0o700);
    builder.recursive(true).create(folder)
}

fn config_folder() -> Result<PathBuf> {
    let folder = |name: &str| std::env::var_os(name).filter(|v| !v.is_empty()).map(PathBuf::from);
    if cfg!(windows) {
        return Ok(folder("LOCALAPPDATA").context("LOCALAPPDATA is not set")?.join("Platrium"));
    }
    let config = folder("XDG_CONFIG_HOME").or_else(|| Some(folder("HOME")?.join(".config")));
    Ok(config.context("HOME is not set, so there is no place for the accounts")?.join("platrium"))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn account(server: &str, user: &str, token: &str) -> Account {
        Account { server: server.into(), user_id: user.into(), email: format!("{user}@example.org"), token: token.into() }
    }

    #[test]
    fn a_user_is_there_once_on_each_server() {
        let home = tempfile::tempdir().unwrap();
        let accounts = Accounts { file: home.path().join("new/platrium/accounts.json") };
        let tokens = || accounts.all().unwrap().into_iter().map(|a| a.token).collect::<Vec<_>>();
        assert!(tokens().is_empty());

        assert!(accounts.add(account("a", "ada", "1")).unwrap().is_none());
        assert!(accounts.add(account("b", "ada", "2")).unwrap().is_none());
        assert!(accounts.add(account("a", "bob", "3")).unwrap().is_none());
        assert_eq!(accounts.add(account("a", "ada", "4")).unwrap().unwrap().token, "1");
        assert_eq!(tokens(), ["4", "2", "3"]);

        accounts.remove(&account("a", "ada", "")).unwrap();
        assert_eq!(tokens(), ["2", "3"]);
    }

    #[test]
    fn a_damaged_file_is_not_overwritten() {
        let home = tempfile::tempdir().unwrap();
        let accounts = Accounts { file: home.path().join("accounts.json") };
        fs::write(&accounts.file, "{").unwrap();
        assert!(accounts.add(account("a", "ada", "1")).is_err());
        assert_eq!(fs::read(&accounts.file).unwrap(), b"{");
    }

    #[cfg(unix)]
    #[test]
    fn only_the_user_can_read_the_tokens() {
        use std::os::unix::fs::PermissionsExt;
        let home = tempfile::tempdir().unwrap();
        let accounts = Accounts { file: home.path().join("platrium/accounts.json") };
        accounts.add(account("a", "ada", "1")).unwrap();
        let mode = |p: &Path| fs::metadata(p).unwrap().permissions().mode() & 0o777;
        assert_eq!((mode(&accounts.file), mode(accounts.file.parent().unwrap())), (0o600, 0o700));
    }
}
