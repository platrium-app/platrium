//! Turns what a platform hands over (a flat list of paths) into the entries the
//! server plans, and builds the paged plan requests.
//!
//! None of this touches the network or a file, so it is tested on its own.

use platrium_restapi::models;
use std::collections::HashMap;

/// The server plans at most this many entries in one call.
pub(crate) const PLAN_PAGE: usize = 1000;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Kind {
    Dir,
    File,
}

/// What a platform registered: a folder, or a file with a size and a way to open it.
#[derive(Clone)]
pub(crate) struct InEntry<S> {
    pub path: String,
    pub kind: Kind,
    pub size: u64,
    pub source: Option<S>,
}

/// One entry of the tree to plan, after normalizing paths and adding the folders
/// that files imply.
#[derive(Debug)]
pub(crate) struct Item<S> {
    pub kind: Kind,
    /// The final path segment: what the server is asked to create.
    pub name: String,
    /// The whole normalized path, for reporting.
    pub path: String,
    /// The folder item this one sits in, or `None` for the target folder itself.
    pub parent: Option<usize>,
    pub size: u64,
    pub source: Option<S>,
}

#[derive(Debug, PartialEq, Eq)]
pub(crate) enum TreeError {
    /// A path that is empty once cleaned, or that climbs out of the tree.
    BadPath(String),
}

impl std::fmt::Display for TreeError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            TreeError::BadPath(p) => write!(f, "invalid path {p:?}: it must be relative and stay inside the upload"),
        }
    }
}

/// Splits a path into clean segments: `/` or `\` separators, no empty or `.`
/// segments, and no `..`, which would climb out of the upload.
pub(crate) fn segments(path: &str) -> Result<Vec<String>, TreeError> {
    let mut out = Vec::new();
    for seg in path.replace('\\', "/").split('/') {
        match seg {
            "" | "." => {}
            ".." => return Err(TreeError::BadPath(path.to_string())),
            s => out.push(s.to_string()),
        }
    }
    if out.is_empty() {
        return Err(TreeError::BadPath(path.to_string()));
    }
    Ok(out)
}

/// Orders entries so every folder comes before what is inside it, creating the
/// folders that paths imply. A folder named more than once is kept once.
pub(crate) fn build_items<S>(entries: Vec<InEntry<S>>) -> Result<Vec<Item<S>>, TreeError> {
    let mut items: Vec<Item<S>> = Vec::new();
    let mut dirs: HashMap<String, usize> = HashMap::new();

    // Returns the index of the folder at the path made of the first n segments.
    fn ensure_dir<S>(items: &mut Vec<Item<S>>, dirs: &mut HashMap<String, usize>, segs: &[String]) -> Option<usize> {
        let mut parent = None;
        for n in 1..=segs.len() {
            let path = segs[..n].join("/");
            parent = Some(match dirs.get(&path) {
                Some(&i) => i,
                None => {
                    items.push(Item {
                        kind: Kind::Dir,
                        name: segs[n - 1].clone(),
                        path: path.clone(),
                        parent,
                        size: 0,
                        source: None,
                    });
                    dirs.insert(path, items.len() - 1);
                    items.len() - 1
                }
            });
        }
        parent
    }

    for e in entries {
        let segs = segments(&e.path)?;
        match e.kind {
            Kind::Dir => {
                ensure_dir(&mut items, &mut dirs, &segs);
            }
            Kind::File => {
                let (name, dir_segs) = segs.split_last().expect("segments are never empty");
                let parent = if dir_segs.is_empty() { None } else { ensure_dir(&mut items, &mut dirs, dir_segs) };
                items.push(Item {
                    kind: Kind::File,
                    name: name.clone(),
                    path: segs.join("/"),
                    parent,
                    size: e.size,
                    source: e.source,
                });
            }
        }
    }
    Ok(items)
}

/// Gives a file a path nothing else in the download has. Names are not unique on
/// the server, but a folder or archive being written holds one thing per path
/// (ignoring case, since the destination may). The first claim keeps its name;
/// later ones get "name (1).ext", "name (2).ext", and so on.
pub(crate) fn unique_path(used: &mut std::collections::HashSet<String>, path: &str) -> String {
    let mut candidate = path.to_string();
    let (dir, name) = match path.rfind('/') {
        Some(i) => (&path[..=i], &path[i + 1..]),
        None => ("", path),
    };
    // A leading dot is not an extension, so ".env" becomes ".env (1)".
    let (stem, ext) = match name.rfind('.') {
        Some(i) if i > 0 => (&name[..i], &name[i..]),
        _ => (name, ""),
    };
    let mut n = 0;
    while !used.insert(candidate.to_lowercase()) {
        n += 1;
        candidate = format!("{dir}{stem} ({n}){ext}");
    }
    candidate
}

/// What building one plan page produced.
pub(crate) struct Page {
    /// The entries to send. Their refs are item indices as strings.
    pub entries: Vec<models::FilesUploadEntry>,
    /// The item index of each entry, in order.
    pub items: Vec<usize>,
    /// Items in the range whose folder failed in an earlier page, so they cannot be planned.
    pub orphans: Vec<usize>,
}

/// Builds the plan request for `items[range]`.
///
/// A parent in the same page is named by its ref. A parent planned in an earlier
/// page is named by the ID the server gave it, which is why pages go in order.
/// `folder_ids[i]` is that ID for folder item `i`, if it was created.
pub(crate) fn plan_page<S>(
    items: &[Item<S>],
    range: std::ops::Range<usize>,
    root_id: &str,
    folder_ids: &[Option<String>],
) -> Page {
    let mut page = Page { entries: Vec::new(), items: Vec::new(), orphans: Vec::new() };
    for i in range.clone() {
        let it = &items[i];
        let mut entry = models::FilesUploadEntry::new(
            i.to_string(),
            match it.kind {
                Kind::Dir => models::FilesUploadEntryKind::Folder,
                Kind::File => models::FilesUploadEntryKind::File,
            },
        );
        entry.name = Some(it.name.clone());
        match it.parent {
            None => entry.parent_id = Some(root_id.to_string()),
            Some(p) if range.contains(&p) => entry.parent_ref = Some(p.to_string()),
            Some(p) => match &folder_ids[p] {
                Some(id) => entry.parent_id = Some(id.clone()),
                None => {
                    page.orphans.push(i);
                    continue;
                }
            },
        }
        if it.kind == Kind::File {
            entry.file_size = Some(it.size as i64);
        }
        page.entries.push(entry);
        page.items.push(i);
    }
    page
}

#[cfg(test)]
mod tests {
    use super::*;

    fn file(path: &str, size: u64) -> InEntry<()> {
        InEntry { path: path.into(), kind: Kind::File, size, source: Some(()) }
    }
    fn dir(path: &str) -> InEntry<()> {
        InEntry { path: path.into(), kind: Kind::Dir, size: 0, source: None }
    }
    fn paths(items: &[Item<()>]) -> Vec<(&str, Kind, Option<usize>)> {
        items.iter().map(|i| (i.path.as_str(), i.kind, i.parent)).collect()
    }

    #[test]
    fn paths_are_normalized() {
        assert_eq!(segments("a/b/c.txt").unwrap(), ["a", "b", "c.txt"]);
        assert_eq!(segments("/a//b/./c\\d").unwrap(), ["a", "b", "c", "d"]);
        for bad in ["", "/", ".", "..", "a/../b", "../a", "a/.."] {
            assert!(segments(bad).is_err(), "{bad:?} must be rejected");
        }
    }

    #[test]
    fn files_imply_their_folders_and_folders_come_first() {
        let items = build_items(vec![file("Photos/Trip/a.jpg", 5), file("Photos/b.jpg", 7), file("top.txt", 1)]).unwrap();
        assert_eq!(
            paths(&items),
            [
                ("Photos", Kind::Dir, None),
                ("Photos/Trip", Kind::Dir, Some(0)),
                ("Photos/Trip/a.jpg", Kind::File, Some(1)),
                ("Photos/b.jpg", Kind::File, Some(0)),
                ("top.txt", Kind::File, None),
            ]
        );
        assert_eq!(items[2].name, "a.jpg");
        assert_eq!(items[2].size, 5);
        // A parent always precedes its children, so a plan page can name it.
        for (i, it) in items.iter().enumerate() {
            assert!(it.parent.is_none_or(|p| p < i));
        }
    }

    #[test]
    fn explicit_folders_are_kept_once_and_empty_ones_survive() {
        let items = build_items(vec![dir("a/b"), file("a/x.txt", 1), dir("a"), dir("a/b"), dir("empty")]).unwrap();
        let dirs: Vec<_> = items.iter().filter(|i| i.kind == Kind::Dir).map(|i| i.path.as_str()).collect();
        assert_eq!(dirs, ["a", "a/b", "empty"]);
    }

    #[test]
    fn the_same_file_path_twice_is_left_to_the_server() {
        let items = build_items(vec![file("a.txt", 1), file("a.txt", 2)]).unwrap();
        assert_eq!(items.len(), 2, "the conflict policy decides what happens to the second");
    }

    #[test]
    fn an_escaping_path_fails_the_whole_build() {
        assert_eq!(build_items(vec![file("ok.txt", 1), file("../evil.txt", 1)]).unwrap_err(), TreeError::BadPath("../evil.txt".into()));
    }

    #[test]
    fn a_page_names_parents_by_ref_or_by_id() {
        let items = build_items(vec![file("d/e/f.txt", 9), file("top.txt", 3)]).unwrap(); // d, d/e, d/e/f.txt, top.txt
        // Everything in one page: refs.
        let all = plan_page(&items, 0..4, "ROOT", &vec![None; 4]);
        assert_eq!(all.items, [0, 1, 2, 3]);
        assert_eq!(all.entries[0].parent_id.as_deref(), Some("ROOT"));
        assert_eq!(all.entries[1].parent_ref.as_deref(), Some("0"));
        assert_eq!(all.entries[2].parent_ref.as_deref(), Some("1"));
        assert_eq!(all.entries[3].parent_id.as_deref(), Some("ROOT"));
        assert_eq!(all.entries[2].file_size, Some(9));
        assert!(all.entries[0].file_size.is_none(), "folders carry no size");
        assert_eq!(all.entries[0].r#ref, "0");

        // Split after the folders: the file is planned by the folder's real id.
        let ids = vec![Some("ID-d".to_string()), Some("ID-de".to_string()), None, None];
        let second = plan_page(&items, 2..4, "ROOT", &ids);
        assert_eq!(second.entries[0].parent_id.as_deref(), Some("ID-de"));
        assert!(second.entries[0].parent_ref.is_none());
    }

    #[test]
    fn download_paths_are_made_unique() {
        let mut used = std::collections::HashSet::new();
        assert_eq!(unique_path(&mut used, "A/same.txt"), "A/same.txt");
        assert_eq!(unique_path(&mut used, "A/same.txt"), "A/same (1).txt");
        assert_eq!(unique_path(&mut used, "A/SAME.txt"), "A/SAME (2).txt", "case only differs on some filesystems");
        assert_eq!(unique_path(&mut used, "B/same.txt"), "B/same.txt", "another folder is another name");
        assert_eq!(unique_path(&mut used, ".env"), ".env");
        assert_eq!(unique_path(&mut used, ".env"), ".env (1)");
        assert_eq!(unique_path(&mut used, "noext"), "noext");
        assert_eq!(unique_path(&mut used, "noext"), "noext (1)");
    }

    #[test]
    fn items_under_a_folder_that_failed_are_orphans() {
        let items = build_items(vec![file("d/f.txt", 1), file("g.txt", 1)]).unwrap();
        let page = plan_page(&items, 1..3, "ROOT", &[None, None, None]);
        assert_eq!(page.orphans, [1]);
        assert_eq!(page.items, [2]);
    }
}
