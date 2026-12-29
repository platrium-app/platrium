//! What a browser can't do with files: open them in other programs, keep them on this computer, and
//! upload them without loading them into the page.

use std::fs::{self, File};
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;

use anyhow::{Context, Result, bail};
use platrium::accounts::{self, state_folder};
use platrium::explorer::shown::Shown;
use platrium::{kept, status};
use platrium_sdk::client::files::{
    Descriptor, DownloadDestination, FileOpener, NetTransferEvent, TransferEventListener, UploadBatch, UploadOptions, UploadOutcome, into_descriptor,
};
use platrium_sync::{clean, shown_path};
use serde::Deserialize;
use tauri::ipc::Channel;
use tauri::{AppHandle, Manager, State};
use tauri_plugin_dialog::DialogExt;

use crate::commands::{Answer, readable};
use crate::programs;
use crate::session::{Current, Session};

/// How long the agent may need to hear of something new.
const PATIENCE: Duration = Duration::from_secs(25);

fn state(session: &Session) -> Result<PathBuf> {
    Ok(state_folder()?.join("accounts").join(session.account.key()))
}

/// The folder that shows the files of the account, if the agent runs.
fn root(session: &Session) -> Option<PathBuf> {
    let status = status::read()?;
    let account = status.accounts.iter().find(|a| a.key == session.account.key())?;
    Some(status.mount.join(&account.folder))
}

/// Where an item is in the folder of the account. Names on Windows can be others than on the server.
fn path_of(state: &Path, id: &str) -> Result<Option<PathBuf>> {
    if cfg!(windows) { Ok(Shown::written(&state.join("explorer.json")).ok().and_then(|shown| shown.path(id))) } else { Ok(shown_path(state, id)?) }
}

/// Where an item is, if the agent knows it already.
pub fn known_place(session: &Session, id: &str) -> Option<PathBuf> {
    Some(root(session)?.join(path_of(&state(session).ok()?, id).ok()??))
}

/// Where an item is that is in these folders, from the drive on. Nothing if the drive isn't shown.
async fn place(session: &Session, folders: &[String], id: &str) -> Result<Option<PathBuf>> {
    if !cfg!(any(target_os = "linux", windows)) {
        return Ok(None);
    }
    let (root, state) = (root(session).context("your files are not shown on this computer right now")?, state(session)?);
    let mut place = root.clone();
    for (depth, id) in folders.iter().map(String::as_str).chain([id]).enumerate() {
        let until = tokio::time::Instant::now() + PATIENCE;
        place = loop {
            // The agent learns what is in a folder when somebody looks.
            let folder = place.clone();
            tokio::task::spawn_blocking(move || fs::read_dir(folder).map(Iterator::count)).await??;
            match path_of(&state, id)? {
                Some(path) => break root.join(path),
                None if depth == 0 => return Ok(None),
                None if tokio::time::Instant::now() > until => bail!("it is not on this computer yet, please try again soon"),
                None => tokio::time::sleep(Duration::from_secs(1)).await,
            }
        };
    }
    Ok(Some(place))
}

/// What to do with an item outside of the window.
#[derive(Deserialize)]
#[serde(rename_all = "lowercase")]
pub enum Way {
    /// Opens a file in the program that the system has for it.
    App,
    /// The same, but the user chooses the program.
    Choose,
    /// Shows where it is.
    Folder,
}

#[tauri::command]
pub async fn open_item(app: AppHandle, folders: Vec<String>, id: String, name: String, way: Way) -> Answer<()> {
    let open = async {
        let session = app.state::<Current>().get()?;
        let known = known_place(&session, &id).filter(|place| place.exists());
        let place = match known {
            Some(place) => place,
            None => match place(&session, &folders, &id).await? {
                Some(place) => place,
                None => download(&app, &session, &id, &name).await?,
            },
        };
        match way {
            Way::App => programs::open(&app, place, false).await,
            Way::Choose => programs::open(&app, place, true).await,
            Way::Folder => Ok(tauri_plugin_opener::reveal_item_in_dir(place)?),
        }
    };
    open.await.map_err(readable)
}

/// For what others shared, which the agent doesn't show. Returns where it is now. Changes to it
/// would stay on this computer, so it can only be read.
async fn download(app: &AppHandle, session: &Session, id: &str, name: &str) -> Result<PathBuf> {
    let folder = app.path().download_dir()?;
    fs::create_dir_all(&folder)?;
    let file = session.sdk.files().create_download_session(id.into(), None).await?;
    let name = clean(name);
    let (stem, ending) = name.rsplit_once('.').map_or((name.as_str(), String::new()), |(stem, ending)| (stem, format!(".{ending}")));
    let mut number = 1;
    let (place, open) = loop {
        let place = folder.join(if number == 1 { name.clone() } else { format!("{stem} ({number}){ending}") });
        match File::create_new(&place) {
            Err(e) if e.kind() == std::io::ErrorKind::AlreadyExists => number += 1,
            open => break (place, open?),
        }
    };
    if let Err(e) = file.stream_to(&DownloadDestination::new(into_descriptor(open))).await {
        let _ = fs::remove_file(&place);
        return Err(e.into());
    }
    let mut rights = fs::metadata(&place)?.permissions();
    rights.set_readonly(true);
    fs::set_permissions(&place, rights)?;
    Ok(place)
}

/// Opens the folder with all files of the account.
#[tauri::command(async)]
pub fn open_folder(session: State<'_, Current>) -> Answer<()> {
    let open = || Ok(open::that_detached(root(&*session.get()?).context("your files are not shown on this computer right now")?)?);
    open().map_err(readable)
}

/// Has the contents of items on this computer from now on, or not any more.
#[tauri::command(async)]
pub fn keep(session: State<'_, Current>, ids: Vec<String>, keep: bool) -> Answer<()> {
    session.get().and_then(|session| kept::set(&session.account.key(), &ids, keep)).map_err(readable)
}

// What the page knew when it was last open

#[tauri::command(async)]
pub fn read_lists(session: State<'_, Current>) -> Option<String> {
    fs::read_to_string(state(&*session.get().ok()?).ok()?.join("lists.json")).ok()
}

#[tauri::command(async)]
pub fn save_lists(session: State<'_, Current>, lists: String) -> Answer<()> {
    let save = || {
        let folder = state(&*session.get()?)?;
        accounts::create_private(&folder)?;
        let new = folder.join("lists.new");
        fs::write(&new, lists)?;
        Ok(fs::rename(new, folder.join("lists.json"))?)
    };
    save().map_err(readable)
}

// Uploads

struct Listener(Channel<NetTransferEvent>);

impl TransferEventListener for Listener {
    fn on_event(&self, event: NetTransferEvent) {
        let _ = self.0.send(event);
    }
}

/// Tells about transfers for as long as this account is shown.
#[tauri::command]
pub fn follow_transfers(session: State<'_, Current>, events: Channel<NetTransferEvent>) -> Answer<()> {
    session.get().map_err(readable)?.sdk.files().on_transfer_event(Box::new(Listener(events)));
    Ok(())
}

#[tauri::command]
pub async fn cancel_transfer(session: State<'_, Current>, id: String) -> Answer<()> {
    session.get().map_err(readable)?.sdk.files().cancel_upload(id).await;
    Ok(())
}

struct Opener;

impl FileOpener for Opener {
    fn open_file(&self, path: String) -> Descriptor {
        File::open(path).map_or(-1, into_descriptor)
    }
}

/// Lets the user choose files or folders and uploads them. Nothing if they chose none.
#[tauri::command]
pub async fn upload(app: AppHandle, folder: String, transfer: String, directories: bool) -> Answer<Vec<UploadOutcome>> {
    let upload = async {
        let session = app.state::<Current>().get()?;
        let dialog = app.dialog().file();
        let chosen = tokio::task::spawn_blocking(move || if directories { dialog.blocking_pick_folders() } else { dialog.blocking_pick_files() });
        let Some(chosen) = chosen.await? else { return Ok(Vec::new()) };
        let batch = UploadBatch::new(Box::new(Opener));
        for path in chosen {
            let path = path.into_path()?;
            let name = path.file_name().context("it has no name")?.to_string_lossy().into_owned();
            add(&batch, &path, name)?;
        }
        let options = UploadOptions { transfer_id: Some(transfer), ..Default::default() };
        Ok(session.sdk.files().upload_batch(folder, &batch, options).await?.outcomes)
    };
    upload.await.map_err(readable)
}

/// Links and the like have no contents of their own, so they stay behind.
fn add(batch: &Arc<UploadBatch>, path: &Path, name: String) -> Result<()> {
    // The SDK takes a backslash for a slash, and the server allows neither in a name.
    if name.contains('\\') {
        bail!("{}: a name can't have a backslash", path.display());
    }
    let read = || path.display().to_string();
    let meta = fs::symlink_metadata(path).with_context(read)?;
    if meta.is_dir() {
        for inside in fs::read_dir(path).with_context(read)? {
            let inside = inside?;
            add(batch, &inside.path(), format!("{name}/{}", inside.file_name().to_string_lossy()))?;
        }
        batch.add_directory(name);
    } else if meta.is_file() {
        batch.add_file(name, meta.len(), path.to_str().context("the name is not text")?.into());
    }
    Ok(())
}
