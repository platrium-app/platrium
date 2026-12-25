//! Which server to use, and the token for it.

use std::fs;
use std::io::{ErrorKind, Write};
use std::os::unix::fs::DirBuilderExt;
use std::path::{Path, PathBuf};

use serde::{Deserialize, Serialize};

use super::error::{Error, Result};

/// It can't be printed with `{:?}`, because of the token.
#[derive(Clone, PartialEq, Serialize, Deserialize)]
pub struct Account {
    /// Without a path, such as https://files.example.org
    pub server: String,
    pub token: String,
}

/// A setting from the environment, unless it is empty.
pub fn setting(name: &str) -> Option<String> {
    std::env::var(name).ok().filter(|v| !v.is_empty())
}

/// The part of an address that says which server it is. People paste links to any page.
pub fn server_address(typed: &str) -> Result<String> {
    let typed = typed.trim();
    let whole = if typed.contains("://") { typed.to_string() } else { format!("https://{typed}") };
    match reqwest::Url::parse(&whole) {
        Ok(url) if matches!(url.scheme(), "http" | "https") => Ok(url.origin().ascii_serialization()),
        _ => Err(Error::usage(format!("{typed:?} is not the address of a server"))),
    }
}

impl Account {
    /// The account to act for: the one in the environment, or else the saved one.
    pub fn current() -> Result<Self> {
        if let Some(server) = setting("PLATRIUM_URL") {
            let token = setting("PLATRIUM_TOKEN").ok_or_else(|| Error::signed_out("PLATRIUM_URL is set, but PLATRIUM_TOKEN is not"))?;
            return Ok(Self { server: server_address(&server)?, token });
        }
        Self::saved()?.ok_or_else(|| Error::signed_out("not signed in, start with \"platrium login\""))
    }

    pub fn saved() -> Result<Option<Self>> {
        Self::read(&file()?)
    }

    pub fn save(&self) -> Result<()> {
        self.write(&file()?)
    }

    pub fn forget() -> Result<()> {
        let file = file()?;
        fs::remove_file(&file).map_err(|e| Error::new(format!("{} can't be removed: {e}", file.display())))
    }

    fn read(file: &Path) -> Result<Option<Self>> {
        let bad = |e: String| Error::new(format!("{} can't be read: {e}", file.display()));
        match fs::read(file) {
            Ok(content) => serde_json::from_slice(&content).map(Some).map_err(|e| bad(e.to_string())),
            Err(e) if e.kind() == ErrorKind::NotFound => Ok(None),
            Err(e) => Err(bad(e.to_string())),
        }
    }

    /// Only the user can read the file, from the moment it exists.
    fn write(&self, file: &Path) -> Result<()> {
        let folder = file.parent().expect("the file is in a folder");
        let written = || -> std::io::Result<()> {
            fs::DirBuilder::new().recursive(true).mode(0o700).create(folder)?;
            let mut new = tempfile::NamedTempFile::new_in(folder)?;
            new.write_all(&serde_json::to_vec_pretty(self)?)?;
            new.persist(file)?;
            Ok(())
        };
        written().map_err(|e| Error::new(format!("{} can't be written: {e}", file.display())))
    }
}

fn file() -> Result<PathBuf> {
    let config = match (setting("XDG_CONFIG_HOME"), setting("HOME")) {
        (Some(config), _) => PathBuf::from(config),
        (None, Some(home)) => Path::new(&home).join(".config"),
        (None, None) => return Err(Error::new("HOME is not set, so there is no place for the sign-in")),
    };
    Ok(config.join("platrium/login.json"))
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::os::unix::fs::PermissionsExt;

    #[test]
    fn only_the_server_of_an_address_counts() {
        for typed in ["https://files.example.org", " files.example.org/ ", "https://files.example.org/folder/abc?x=1"] {
            assert_eq!(server_address(typed).unwrap(), "https://files.example.org");
        }
        assert_eq!(server_address("http://localhost:3000").unwrap(), "http://localhost:3000");
        for typed in ["", "ftp://files.example.org", "https://"] {
            assert_eq!(server_address(typed).unwrap_err().exit, 2, "{typed:?}");
        }
    }

    #[test]
    fn the_saved_token_is_private() {
        let home = tempfile::tempdir().unwrap();
        let file = home.path().join("new/platrium/login.json");
        assert!(Account::read(&file).unwrap().is_none());

        let account = Account { server: "https://a.example".into(), token: "plt_1".into() };
        account.write(&file).unwrap();
        let mode = |p: &Path| fs::metadata(p).unwrap().permissions().mode() & 0o777;
        assert_eq!((mode(&file), mode(file.parent().unwrap())), (0o600, 0o700));
        assert!(Account::read(&file).unwrap() == Some(account));

        fs::write(&file, "{").unwrap();
        assert!(Account::read(&file).is_err());
    }
}
