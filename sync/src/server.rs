//! What the sync of an account asks of its server.

use std::collections::HashMap;
use std::future::Future;

use graphql_client::{GraphQLQuery, Response};
use platrium_restapi::apis::configuration::Configuration;
use platrium_restapi::apis::{self, sync_api};
use platrium_restapi::models;
use platrium_sdk::client::PlatriumClient;
use platrium_sdk::client::files::DownloadSession;
use platrium_sdk::errors::PlatriumError;
use reqwest::StatusCode;

use super::{Error, Result};
use queries::{FolderContents, OneItem, folder_contents, one_item};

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
            return Err(match code {
                Some("NOT_FOUND" | "FORBIDDEN") => Error::Gone,
                Some("UNAUTHENTICATED") => Error::SignedOut,
                _ => Error::Failed(e.message),
            });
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
        let contents = self.ask::<FolderContents>(variables).await?.folder_contents;
        Ok(Page {
            items: contents.edges.into_iter().map(|e| e.node.into()).collect(),
            next: contents.page_info.end_cursor.filter(|_| contents.page_info.has_next_page),
        })
    }

    async fn item(&self, id: &str) -> Result<Item> {
        Ok(self.ask::<OneItem>(one_item::Variables { id: id.into() }).await?.item.ok_or(Error::Gone)?.into())
    }

    async fn open(&self, id: &str, version: &str) -> Result<DownloadSession> {
        self.sdk.files().create_download_session(id.into(), Some(version.into())).await.map_err(sdk_error)
    }

    async fn read(&self, file: &DownloadSession, start: u64, end: u64) -> Result<Vec<u8>> {
        file.read_range(start, end).await.map_err(sdk_error)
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
                }
            }
        }
    };
}
from_graphql!(folder_contents);
from_graphql!(one_item);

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
        PlatriumError::Forbidden(_) | PlatriumError::NotFound(_) => Error::Gone,
        e => Error::Failed(e.message().into()),
    }
}
