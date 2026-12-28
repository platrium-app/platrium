//! `platrium ls`

use crate::shared::error::{Error, Result};
use crate::shared::output;
use crate::shared::path;
use crate::shared::server::{Item, Server};

pub async fn run(path: Option<&str>, json: bool) -> Result<()> {
    let server = Server::current()?;
    let mut items = match path.map(|p| path::on_server(p).unwrap_or(p)) {
        None | Some("") => server.drives().await?,
        Some(path) => match path::find_item(&server, path).await? {
            file if file.is_file() => vec![file],
            folder => server.contents(&folder).await?,
        },
    };
    items.sort_by(|a, b| a.name.cmp(&b.name));
    if json {
        return output::print(&(serde_json::to_string_pretty(&items).map_err(Error::new)? + "\n"));
    }
    output::print(&items.iter().map(line).collect::<String>())
}

/// The size, the day of the last change, and the name. A folder ends with a slash.
fn line(item: &Item) -> String {
    let size = item.size.map_or("-".into(), output::size);
    let day = item.updated_at.get(..10).unwrap_or_default();
    let slash = if item.is_file() { "" } else { "/" };
    format!("{size:>9}  {day}  {}{slash}\n", output::printable(&item.name))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::shared::server::Kind;

    #[test]
    fn a_line_and_its_json() {
        let mut item = Item {
            kind: Kind::File,
            name: "a\nb".into(),
            id: "1".into(),
            size: Some(1500),
            version_id: Some("2".into()),
            updated_at: "2026-12-24T10:00:00Z".into(),
        };
        assert_eq!(line(&item), "   1.5 kB  2026-12-24  a?b\n");
        let json = serde_json::to_value(&item).unwrap();
        assert_eq!((json["type"].as_str(), json["name"].as_str(), json["size"].as_u64()), (Some("file"), Some("a\nb"), Some(1500)));

        item = Item { kind: Kind::Folder, size: None, ..item };
        assert_eq!(line(&item), "        -  2026-12-24  a?b/\n");
        assert!(serde_json::to_value(&item).unwrap().get("size").is_none());
    }
}
