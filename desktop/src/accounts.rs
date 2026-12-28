//! Who is signed in on this computer, and their tokens.

use std::fs;
use std::io::{ErrorKind, Write};
use std::path::{Path, PathBuf};

use anyhow::{Context, Result, bail};
use platrium_sdk::client::PlatriumClient;
use platrium_sdk::errors::PlatriumError;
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
    /// Tells accounts apart, and is the name of the folder with what belongs to one.
    pub fn key(&self) -> String {
        format!("{}@{}", self.user_id, self.host().replace([':', '/'], "_"))
    }

    pub fn host(&self) -> &str {
        self.server.split_once("://").map_or(&self.server, |(_, host)| host)
    }

    fn is_same(&self, other: &Self) -> bool {
        (&self.server, &self.user_id) == (&other.server, &other.user_id)
    }

    /// Whether this is who somebody means by "ada@example.org" or "ada@example.org@files.example.org".
    fn is_called(&self, name: &str) -> bool {
        name.strip_prefix(&self.email).is_some_and(|rest| rest.is_empty() || rest.strip_prefix('@') == Some(self.host()))
    }

    /// Makes the token useless everywhere. For an account that is gone from here.
    pub async fn end_token(&self) -> Result<()> {
        let end = async {
            let auth = PlatriumClient::with_token(&format!("{}/api", self.server), &self.token)?.auth();
            if let Some(this) = auth.list_clients().await?.into_iter().find(|c| c.current) {
                auth.revoke_client(this.id).await?;
            }
            Ok(())
        };
        match end.await {
            // It has ended already.
            Ok(()) | Err(PlatriumError::Unauthorized(_)) => Ok(()),
            Err(e) => bail!("the old token still works until you remove it at {}/settings/devices: {}", self.server, e.message()),
        }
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

    /// The account that is meant, which has to be said if there are several.
    pub fn choose(&self, name: Option<&str>) -> Result<Account> {
        let mut meant = self.all()?;
        meant.retain(|a| name.is_none_or(|name| a.is_called(name)));
        match (meant.pop(), meant.is_empty(), name) {
            (Some(account), true, _) => Ok(account),
            (None, _, _) => bail!("there is no such account, \"platrium accounts\" lists them"),
            (_, _, None) => bail!("several accounts are signed in, choose one with --account EMAIL"),
            (_, _, Some(name)) => bail!("{name} is signed in to several servers, choose one with --account EMAIL@SERVER"),
        }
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

/// A setting from the environment, unless it is empty.
pub fn setting(name: &str) -> Option<String> {
    std::env::var(name).ok().filter(|v| !v.is_empty())
}

pub fn create_private(folder: &Path) -> std::io::Result<()> {
    let mut builder = fs::DirBuilder::new();
    #[cfg(unix)]
    std::os::unix::fs::DirBuilderExt::mode(&mut builder, 0o700);
    builder.recursive(true).create(folder)
}

/// Where the agent keeps what it knows.
pub fn state_folder() -> Result<PathBuf> {
    if cfg!(windows) { config_folder() } else { xdg_folder("XDG_STATE_HOME", ".local/state") }
}

fn config_folder() -> Result<PathBuf> {
    if cfg!(windows) {
        return Ok(Path::new(&setting("LOCALAPPDATA").context("LOCALAPPDATA is not set")?).join("Platrium"));
    }
    xdg_folder("XDG_CONFIG_HOME", ".config")
}

/// Contents that can be downloaded again.
pub fn cache_folder() -> Result<PathBuf> {
    if cfg!(windows) { Ok(config_folder()?.join("cache")) } else { xdg_folder("XDG_CACHE_HOME", ".cache") }
}

/// Contents that couldn't be saved on the server. The user looks here.
pub fn rescue_folder() -> Result<PathBuf> {
    let folder = if cfg!(windows) { config_folder()? } else { xdg_folder("XDG_DATA_HOME", ".local/share")? };
    Ok(folder.join("unsent"))
}

/// Our folder in one of the places that Linux has for each kind of file.
fn xdg_folder(name: &str, usual: &str) -> Result<PathBuf> {
    match setting(name) {
        Some(folder) => Ok(Path::new(&folder).join("platrium")),
        None => Ok(home()?.join(usual).join("platrium")),
    }
}

pub fn home() -> Result<PathBuf> {
    let name = if cfg!(windows) { "USERPROFILE" } else { "HOME" };
    Ok(setting(name).with_context(|| format!("{name} is not set"))?.into())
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
    fn several_accounts_have_to_be_told_apart() {
        let home = tempfile::tempdir().unwrap();
        let accounts = Accounts { file: home.path().join("accounts.json") };
        let choose = |name: Option<&str>| accounts.choose(name).map(|a| a.token).ok();
        assert_eq!(choose(None), None);
        accounts.add(account("https://a.example", "ada", "1")).unwrap();
        assert_eq!(choose(None).as_deref(), Some("1"));
        accounts.add(account("https://b.example", "ada", "2")).unwrap();
        accounts.add(account("https://b.example", "bob", "3")).unwrap();
        assert_eq!((choose(None), choose(Some("ada@example.org")), choose(Some("bob"))), (None, None, None));
        assert_eq!(choose(Some("bob@example.org")).as_deref(), Some("3"));
        assert_eq!(choose(Some("ada@example.org@b.example")).as_deref(), Some("2"));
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
