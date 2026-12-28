//! Paths on the server, such as ":Team/Reports/q4.pdf": a drive, then folders.

use unicode_normalization::UnicodeNormalization;

use super::error::{Error, Result};
use super::server::{Item, Server};

/// The path on the server that an argument of `cp` means, or `None` if it is a local one.
pub fn on_server(argument: &str) -> Option<&str> {
    argument.strip_prefix(':')
}

/// The form in which the server keeps names. macOS writes accents differently.
pub fn clean(name: &str) -> String {
    name.nfc().collect()
}

/// Where a path leads.
#[derive(Debug)]
pub struct Place {
    /// The last part of the path.
    pub name: String,
    /// The folder or drive it is in. A drive is in none.
    pub parent: Option<Item>,
    /// What is there, if anything is.
    pub item: Option<Item>,
}

/// Follows a path. Only its last part may be missing.
pub async fn find(server: &Server, path: &str) -> Result<Place> {
    let path = clean(path.trim_matches('/'));
    if path.is_empty() {
        return Err(Error::usage("the path needs a drive, such as \":My Drive\""));
    }
    let (drive, rest) = drive_of(server.drives().await?, &path)?;
    let mut place = Place { name: drive.name.clone(), parent: None, item: Some(drive) };
    for name in rest.split('/').filter(|part| !part.is_empty()) {
        let parent = match place.item {
            Some(item) if !item.is_file() => item,
            _ => return Err(Error::not_found(format!("there is no folder \"{}\" in \":{path}\"", place.name))),
        };
        let item = only(server.contents(&parent).await?, name)?;
        place = Place { name: name.into(), parent: Some(parent), item };
    }
    Ok(place)
}

/// Follows a path to something that exists.
pub async fn find_item(server: &Server, path: &str) -> Result<Item> {
    find(server, path).await?.item.ok_or_else(|| Error::not_found(format!("there is no \":{}\"", path.trim_matches('/'))))
}

/// The drive that a path starts with, and the rest of the path. The name of a drive can have a
/// slash in it, unlike other names.
fn drive_of(drives: Vec<Item>, path: &str) -> Result<(Item, String)> {
    let rest_in = |drive: &Item| {
        let rest = path.strip_prefix(clean(&drive.name).as_str())?;
        (rest.is_empty() || rest.starts_with('/')).then(|| rest.to_string())
    };
    let mut fitting = drives.into_iter().filter_map(|d| rest_in(&d).map(|rest| (d, rest)));
    match (fitting.next(), fitting.next()) {
        (Some(one), None) => Ok(one),
        (Some((a, _)), Some((b, _))) => {
            Err(Error::new(format!("\":{path}\" can mean the drive \"{}\" or the drive \"{}\", rename one to use it here", a.name, b.name)))
        }
        _ => Err(Error::not_found(format!("there is no drive \"{}\", \"platrium ls\" lists them", path.split('/').next().unwrap_or(path)))),
    }
}

/// The item with a name. Several can have the same one, and then it isn't clear which is meant.
pub fn only(items: Vec<Item>, name: &str) -> Result<Option<Item>> {
    let mut named = items.into_iter().filter(|i| i.name == name);
    match (named.next(), named.next()) {
        (_, Some(_)) => Err(Error::new(format!("several items are named \"{name}\", rename them to use one here"))),
        (item, None) => Ok(item),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::shared::server::Kind;

    fn drive(name: &str) -> Item {
        Item { kind: Kind::Drive, name: name.into(), id: name.into(), size: None, version_id: None, updated_at: String::new() }
    }

    #[test]
    fn a_colon_means_the_server() {
        assert_eq!(on_server(":Team/a:b"), Some("Team/a:b"));
        assert_eq!(on_server("./:Team"), None);
        assert_eq!(on_server("Team"), None);
    }

    #[test]
    fn the_drive_comes_first() {
        let drives = || vec![drive("Team"), drive("R/D"), drive("Teams")];
        let of = |path: &str| drive_of(drives(), path).map(|(d, rest)| (d.name, rest));
        assert_eq!(of("Team").unwrap(), ("Team".into(), "".into()));
        assert_eq!(of("Teams/a/b").unwrap(), ("Teams".into(), "/a/b".into()));
        assert_eq!(of("R/D/a").unwrap(), ("R/D".into(), "/a".into()));
        assert_eq!(of("team").unwrap_err().exit, 4, "names are exact");
        assert_eq!(of("R").unwrap_err().exit, 4);
    }

    #[test]
    fn a_name_that_fits_twice_is_refused() {
        for drives in [["Team", "Team"], ["R", "R/D"]] {
            let e = drive_of(drives.map(drive).into(), &format!("{}/x", drives[1])).unwrap_err();
            assert!(e.message.contains("rename one"), "{e}");
        }
        assert!(only(vec![drive("a"), drive("a")], "a").is_err());
        assert_eq!(only(vec![drive("a"), drive("b")], "b").unwrap(), Some(drive("b")));
        assert_eq!(only(vec![drive("a")], "b").unwrap(), None);
    }

    #[test]
    fn accents_are_written_one_way() {
        assert_eq!(clean("Cafe\u{301}"), "Café");
    }
}
