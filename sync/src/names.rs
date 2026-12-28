//! Names as this computer can show them. The server's names never change because of it.

use unicode_normalization::UnicodeNormalization;

use super::{Error, Result};

/// The longest name that Linux takes, in bytes.
const LONGEST: usize = 255;

/// The name on the server, without what can't be in a name here.
pub fn clean(name: &str) -> String {
    match name {
        "" | "." | ".." => "_".into(),
        _ => numbered(&composed(name).replace(['/', '\0'], "_"), None),
    }
}

/// Accents can be written in two ways. The server has only this one.
pub fn composed(name: &str) -> String {
    name.nfc().collect()
}

/// A name that somebody gives here, as the server will have it.
pub fn given(name: &str) -> Result<String> {
    if name.contains(|c: char| c == '\\' || c == '/' || c.is_ascii_control()) {
        return Err(Error::Invalid);
    }
    Ok(composed(name))
}

/// Whether programs use such names only while they work. These files stay on this computer.
pub fn is_temporary(name: &str) -> bool {
    let starts = ["~$", ".~lock.", ".goutputstream-", ".fuse_hidden", ".Trash-", ".nfs", ".#"];
    let ends = [".swp", ".swo", ".swx", ".part", ".crdownload", ".tmp"];
    starts.iter().any(|s| name.starts_with(s)) || ends.iter().any(|e| name.ends_with(e)) || name == "4913"
}

/// The name for the second item called the same, the third and so on: "Logo (2).png".
pub fn numbered(name: &str, number: Option<usize>) -> String {
    // What looks like an ending may be the rest of a sentence.
    let dot = name.rfind('.').filter(|dot| *dot > 0 && name.len() - dot <= 16).unwrap_or(name.len());
    let (stem, ending) = name.split_at(dot);
    let ending = number.map_or(ending.to_string(), |n| format!(" ({n}){ending}"));
    let mut length = stem.len().min(LONGEST - ending.len());
    while !stem.is_char_boundary(length) {
        length -= 1;
    }
    format!("{}{ending}", &stem[..length])
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn every_name_can_be_shown() {
        assert_eq!(clean("a/b"), "a_b");
        assert_eq!((clean(".."), clean("")), ("_".into(), "_".into()));
        assert_eq!(clean("Café.png"), "Café.png");
        let long = clean(&format!("{}.png", "é".repeat(200)));
        assert!(long.len() <= LONGEST && long.ends_with("é.png"));
    }

    #[test]
    fn numbers_go_before_the_ending() {
        assert_eq!(numbered("Logo.png", Some(2)), "Logo (2).png");
        assert_eq!(numbered(".profile", Some(3)), ".profile (3)");
        assert_eq!(numbered("Logo", Some(2)), "Logo (2)");
        assert_eq!(numbered(&"x".repeat(255), Some(12)).len(), LONGEST);
    }
}
