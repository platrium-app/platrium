//! What the sync of an account asks of its server.

use std::collections::HashMap;
use std::fs::File;
use std::future::Future;

use graphql_client::{GraphQLQuery, Response};
use platrium_restapi::apis::configuration::Configuration;
use platrium_restapi::apis::{self, sync_api};
use platrium_restapi::models;
use platrium_sdk::client::PlatriumClient;
use platrium_sdk::client::files::{DownloadSession, UploadSource, into_descriptor};
use platrium_sdk::errors::PlatriumError;
use reqwest::StatusCode;

use super::{Error, Result};
use queries::*;

/// A drive, a folder or a file as the server has it.
#[derive(Clone, Debug, PartialEq)]
pub struct Item {
    pub id: String,
    /// Nothing for a drive.
    pub parent: Option<String>,
    pub name: String,
    /// The current version and its size. Nothing for a folder.
    pub file: Option<(String, u64)>,
    /// In milliseconds since 1970.
    pub created: i64,
    pub updated: i64,
    pub rights: Rights,
}

/// What the user may do with an item, as far as it matters here.
#[derive(Clone, Copy, Debug, PartialEq)]
pub struct Rights(pub u8);

impl Rights {
    /// Add something to a folder.
    pub const CREATE: Self = Self(1);
    /// Change the contents or the name.
    pub const EDIT: Self = Self(2);
    pub const MOVE: Self = Self(4);
    pub const TRASH: Self = Self(8);
    pub const ALL: Self = Self(15);

    pub fn include(self, right: Self) -> bool {
        self.0 & right.0 == right.0
    }

    fn named(names: &[String]) -> Self {
        let rights = [("CREATE", Self::CREATE), ("EDIT", Self::EDIT), ("MOVE", Self::MOVE), ("TRASH", Self::TRASH)];
        Self(rights.iter().filter(|(name, _)| names.iter().any(|n| n == name)).map(|(_, right)| right.0).sum())
    }
}

/// A drive, with a token that stands for how it is now.
#[derive(Clone)]
pub struct Root {
    pub item: Item,
    pub token: String,
}

/// One page of a folder, and where the next one starts.
pub struct Page {
    pub items: Vec<Item>,
    pub next: Option<String>,
}

pub struct Change {
    pub id: String,
    /// Nothing if the user can't reach it any more.
    pub item: Option<Item>,
    /// Everything in this folder has to be listed again.
    pub relist: bool,
}

pub struct Changes {
    pub changes: Vec<Change>,
    pub next: String,
    pub more: bool,
}

/// A trait, so that tests can lose answers and change things behind the client's back.
pub trait Server: Send + Sync + 'static {
    /// A version of a file that is open for reading.
    type File: Send + Sync + 'static;

    fn drives(&self) -> impl Future<Output = Result<Vec<Root>>> + Send;
    fn changes(&self, drive: &str, since: &str) -> impl Future<Output = Result<Changes>> + Send;
    fn contents(&self, folder: &str, after: Option<String>) -> impl Future<Output = Result<Page>> + Send;
    fn item(&self, id: &str) -> impl Future<Output = Result<Item>> + Send;
    fn open(&self, id: &str, version: &str) -> impl Future<Output = Result<Self::File>> + Send;
    /// The bytes from `start` up to and with `end`.
    fn read(&self, file: &Self::File, start: u64, end: u64) -> impl Future<Output = Result<Vec<u8>>> + Send;

    /// Returns the ID of the new folder.
    fn create_folder(&self, parent: &str, name: &str) -> impl Future<Output = Result<String>> + Send;
    /// Returns the ID of the new file, and its version.
    fn create_file(&self, parent: &str, name: &str, content: File) -> impl Future<Output = Result<(String, String)>> + Send;
    /// Returns the new version. If somebody saved since `base`, theirs stays in the history.
    fn save(&self, id: &str, base: Option<String>, content: File) -> impl Future<Output = Result<String>> + Send;
    fn rename(&self, id: &str, name: &str) -> impl Future<Output = Result<()>> + Send;
    fn move_to(&self, id: &str, parent: &str) -> impl Future<Output = Result<()>> + Send;
    fn trash(&self, id: &str) -> impl Future<Output = Result<()>> + Send;
    fn restore(&self, id: &str) -> impl Future<Output = Result<()>> + Send;
}

/// Made from `queries.graphql` and the schema by `build.rs`.
#[allow(unused_imports)]
mod queries {
    type DateTime = chrono::DateTime<chrono::FixedOffset>;
    type Int64 = u64;
    include!(concat!(env!("OUT_DIR"), "/queries.rs"));
}

const PAGE: i64 = 500;

/// A Platrium server.
pub struct RemoteServer {
    sdk: PlatriumClient,
    rest: Configuration,
    http: reqwest::Client,
    graphql: String,
    token: String,
}

impl RemoteServer {
    /// `address` has no path, such as https://files.example.org
    pub fn new(address: &str, token: &str) -> Result<Self> {
        let api = format!("{address}/api");
        Ok(Self {
            sdk: PlatriumClient::with_token(&api, token).map_err(sdk_error)?,
            rest: Configuration { base_path: api, bearer_access_token: Some(token.into()), ..Default::default() },
            http: reqwest::Client::new(),
            graphql: format!("{address}/graphql"),
            token: token.into(),
        })
    }

    async fn ask<Q: GraphQLQuery>(&self, variables: Q::Variables) -> Result<Q::ResponseData> {
        let request = self.http.post(&self.graphql).bearer_auth(&self.token).json(&Q::build_query(variables));
        let answer = request.send().await.map_err(|e| Error::Failed(e.to_string()))?;
        match answer.status() {
            StatusCode::OK => {}
            StatusCode::UNAUTHORIZED => return Err(Error::SignedOut),
            status => return Err(Error::Failed(format!("the server answered with HTTP {status}"))),
        }
        let answer: Response<Q::ResponseData> = answer.json().await.map_err(|e| Error::Failed(e.to_string()))?;
        if let Some(e) = answer.errors.unwrap_or_default().into_iter().next() {
            let code = e.extensions.as_ref().and_then(|e: &HashMap<_, _>| e.get("code")).and_then(|c| c.as_str());
            return Err(graphql_error(code.unwrap_or_default(), e.message));
        }
        answer.data.ok_or_else(|| Error::Failed("the server gave an empty answer".into()))
    }
}

impl Server for RemoteServer {
    type File = DownloadSession;

    /// Without what others shared with the user.
    async fn drives(&self) -> Result<Vec<Root>> {
        let roots = sync_api::sync_roots(&self.rest).await.map_err(rest_error)?.roots;
        Ok(roots.into_iter().filter(|r| r.item.id == r.drive_id).map(|r| Root { item: (*r.item).into(), token: r.token }).collect())
    }

    async fn changes(&self, drive: &str, since: &str) -> Result<Changes> {
        let page = sync_api::sync_changes(&self.rest, drive, since, None).await.map_err(rest_error)?;
        let changes = page.changes.into_iter().map(|c| Change { id: c.id, item: c.item.map(|i| (*i).into()), relist: c.relist });
        Ok(Changes { changes: changes.collect(), next: page.next, more: page.more })
    }

    async fn contents(&self, folder: &str, after: Option<String>) -> Result<Page> {
        let variables = folder_contents::Variables { folder_id: folder.into(), first: PAGE, after };
        let contents = self.ask::<FolderContents>(variables).await.map_err(unseen)?.folder_contents;
        Ok(Page {
            items: contents.edges.into_iter().map(|e| e.node.into()).collect(),
            next: contents.page_info.end_cursor.filter(|_| contents.page_info.has_next_page),
        })
    }

    async fn item(&self, id: &str) -> Result<Item> {
        Ok(self.ask::<OneItem>(one_item::Variables { id: id.into() }).await.map_err(unseen)?.item.ok_or(Error::Gone)?.into())
    }

    async fn open(&self, id: &str, version: &str) -> Result<DownloadSession> {
        self.sdk.files().create_download_session(id.into(), Some(version.into())).await.map_err(sdk_error).map_err(unseen)
    }

    async fn read(&self, file: &DownloadSession, start: u64, end: u64) -> Result<Vec<u8>> {
        file.read_range(start, end).await.map_err(sdk_error).map_err(unseen)
    }

    async fn create_folder(&self, parent: &str, name: &str) -> Result<String> {
        let variables = create_folder::Variables { parent_id: parent.into(), name: name.into() };
        Ok(self.ask::<CreateFolder>(variables).await?.create_folder.id)
    }

    async fn create_file(&self, parent: &str, name: &str, content: File) -> Result<(String, String)> {
        let source = UploadSource::new(name.into(), into_descriptor(content));
        let made = self.sdk.files().upload(parent.into(), &source, None).await.map_err(sdk_error)?;
        Ok((made.file_id, made.version_id))
    }

    async fn save(&self, id: &str, base: Option<String>, content: File) -> Result<String> {
        let source = UploadSource::new(String::new(), into_descriptor(content));
        Ok(self.sdk.files().overwrite(id.into(), &source, None, base).await.map_err(sdk_error)?.version_id)
    }

    async fn rename(&self, id: &str, name: &str) -> Result<()> {
        self.ask::<RenameItem>(rename_item::Variables { id: id.into(), name: name.into() }).await.map(|_| ())
    }

    async fn move_to(&self, id: &str, parent: &str) -> Result<()> {
        self.ask::<MoveItem>(move_item::Variables { id: id.into(), parent_id: parent.into() }).await.map(|_| ())
    }

    async fn trash(&self, id: &str) -> Result<()> {
        let failures = self.ask::<DeleteItem>(delete_item::Variables { id: id.into() }).await?.failures;
        failures.into_iter().next().map_or(Ok(()), |f| Err(graphql_error(&f.code, f.message)))
    }

    async fn restore(&self, id: &str) -> Result<()> {
        let failures = self.ask::<RestoreItem>(restore_item::Variables { id: id.into() }).await?.failures;
        failures.into_iter().next().map_or(Ok(()), |f| Err(graphql_error(&f.code, f.message)))
    }
}

impl From<models::SyncItem> for Item {
    fn from(item: models::SyncItem) -> Self {
        Self {
            id: item.id,
            parent: item.parent_id,
            name: item.name,
            file: item.version_id.map(|version| (version, item.size.unwrap_or(0).max(0) as u64)),
            created: item.created_at.timestamp_millis(),
            updated: item.updated_at.timestamp_millis(),
            rights: Rights::named(&item.capabilities),
        }
    }
}

macro_rules! from_graphql {
    ($query:ident) => {
        impl From<$query::Known> for Item {
            fn from(item: $query::Known) -> Self {
                Self {
                    id: item.id,
                    parent: item.parent_id,
                    name: item.name,
                    file: match item.on {
                        $query::KnownOn::File(file) => Some((file.version_id, file.size)),
                        $query::KnownOn::Folder => None,
                    },
                    created: item.created_at.timestamp_millis(),
                    updated: item.updated_at.timestamp_millis(),
                    rights: Rights::named(&item.my_capabilities),
                }
            }
        }
    };
}
from_graphql!(folder_contents);
from_graphql!(one_item);

/// What the user may not see looks as if it wasn't there.
fn unseen(e: Error) -> Error {
    if matches!(e, Error::Refused(_)) { Error::Gone } else { e }
}

fn graphql_error(code: &str, message: String) -> Error {
    match code {
        "NOT_FOUND" => Error::Gone,
        "UNAUTHENTICATED" => Error::SignedOut,
        "FORBIDDEN" | "CONFLICT" | "BAD_REQUEST" | "STORAGE_FULL" => Error::Refused(message),
        _ => Error::Failed(message),
    }
}

fn rest_error<T>(e: apis::Error<T>) -> Error {
    match e {
        apis::Error::ResponseError(answer) => match answer.status.as_u16() {
            401 => Error::SignedOut,
            403 | 404 => Error::Gone,
            410 => Error::Expired,
            status => Error::Failed(format!("the server answered with HTTP {status}")),
        },
        e => Error::Failed(e.to_string()),
    }
}

fn sdk_error(e: PlatriumError) -> Error {
    match e {
        PlatriumError::Unauthorized(_) => Error::SignedOut,
        PlatriumError::NotFound(_) => Error::Gone,
        PlatriumError::Forbidden(why) | PlatriumError::Conflict(why) | PlatriumError::BadRequest(why) | PlatriumError::StorageFull(why) => Error::Refused(why),
        e => Error::Failed(e.message().into()),
    }
}
