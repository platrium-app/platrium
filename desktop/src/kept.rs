//! What the user wants to have on this computer, also without a connection: a list of IDs for each
//! account, in a file that the agent looks at.

use std::fs;
use std::io::{ErrorKind, Write};
use std::path::PathBuf;

use anyhow::Result;

use crate::accounts::{create_private, state_folder};

fn file(account: &str) -> Result<PathBuf> {
    Ok(state_folder()?.join("accounts").join(account).join("kept.json"))
}

pub fn read(account: &str) -> Result<Vec<String>> {
    match fs::read(file(account)?) {
        Err(e) if e.kind() == ErrorKind::NotFound => Ok(Vec::new()),
        ids => Ok(serde_json::from_slice(&ids?)?),
    }
}

pub fn set(account: &str, ids: &[String], keep: bool) -> Result<()> {
    let mut kept = read(account)?;
    kept.retain(|id| !ids.contains(id));
    if keep {
        kept.extend_from_slice(ids);
    }
    write(account, &kept)
}

pub fn write(account: &str, kept: &[String]) -> Result<()> {
    let file = file(account)?;
    let folder = file.parent().expect("it is in one");
    create_private(folder)?;
    let mut new = tempfile::NamedTempFile::new_in(folder)?;
    new.write_all(&serde_json::to_vec(kept)?)?;
    new.persist(&file)?;
    Ok(())
}
