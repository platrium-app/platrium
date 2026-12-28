//! The signed-in side of a server: its GraphQL API, and the SDK for contents.

use std::collections::HashMap;

use graphql_client::{GraphQLQuery, Response};
use platrium_sdk::client::PlatriumClient;
use reqwest::StatusCode;
use serde::Serialize;

use platrium::accounts::{Account, Accounts, setting};
use platrium::signin::server_address;
use super::error::{Error, Result};
use queries::*;

/// Made from `queries.graphql` and the schema by `build.rs`.
#[allow(unused_imports)]
mod queries {
    type DateTime = String;
    type Int64 = u64;
    include!(concat!(env!("OUT_DIR"), "/queries.rs"));
}

const PAGE: i64 = 500;

pub struct Server {
    pub sdk: PlatriumClient,
    address: String,
    token: String,
    http: reqwest::Client,
}

#[derive(Clone, Copy, Debug, PartialEq, Serialize)]
#[serde(rename_all = "lowercase")]
pub enum Kind {
    Drive,
    Folder,
    File,
}

/// A drive, a folder or a file.
#[derive(Clone, Debug, PartialEq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Item {
    #[serde(rename = "type")]
    pub kind: Kind,
    pub name: String,
    pub id: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub size: Option<u64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub version_id: Option<String>,
    pub updated_at: String,
}

impl Item {
    pub fn is_file(&self) -> bool {
        self.kind == Kind::File
    }
}

impl Server {
    /// For the account in the environment, or else a saved one.
    pub fn current(chosen: Option<&str>) -> Result<Self> {
        if let Some(server) = setting("PLATRIUM_URL") {
            let token = setting("PLATRIUM_TOKEN").ok_or_else(|| Error::signed_out("PLATRIUM_URL is set, but PLATRIUM_TOKEN is not"))?;
            return Self::new(server_address(&server).map_err(Error::usage)?, token);
        }
        let accounts = Accounts::open()?;
        if accounts.all()?.is_empty() {
            return Err(Error::signed_out("not signed in, start with \"platrium login\""));
        }
        let Account { server, token, .. } = accounts.choose(chosen)?;
        Self::new(server, token)
    }

    fn new(address: String, token: String) -> Result<Self> {
        let sdk = PlatriumClient::with_token(&format!("{address}/api"), &token)
            .map_err(|_| Error::usage("that is not a token"))?;
        Ok(Self { sdk, address, token, http: reqwest::Client::new() })
    }

    /// The link that opens an item in the web app.
    pub fn link(&self, item: &Item) -> String {
        format!("{}/{}/{}", self.address, if item.is_file() { "file" } else { "folder" }, item.id)
    }

    pub async fn drives(&self) -> Result<Vec<Item>> {
        let answer = self.ask::<Drives>(drives::Variables).await?;
        let item = |d: drives::DrivesDrives| Item {
            kind: Kind::Drive,
            name: d.name,
            id: d.id,
            size: None,
            version_id: None,
            updated_at: d.updated_at,
        };
        Ok(answer.drives.into_iter().map(item).collect())
    }

    /// What is in a folder or drive.
    pub async fn contents(&self, folder: &Item) -> Result<Vec<Item>> {
        use folder_contents::{FolderContentsFolderContentsEdgesNodeOn as On, Variables};
        let mut items = Vec::new();
        let mut after = None;
        loop {
            let page = Variables { folder_id: folder.id.clone(), first: PAGE, after };
            let contents = self.ask::<FolderContents>(page).await?.folder_contents;
            items.extend(contents.edges.into_iter().map(|e| {
                let (kind, size, version_id) = match e.node.on {
                    On::File(file) => (Kind::File, Some(file.size), Some(file.version_id)),
                    On::Folder => (Kind::Folder, None, None),
                };
                Item { kind, name: e.node.name, id: e.node.id, size, version_id, updated_at: e.node.updated_at }
            }));
            after = contents.page_info.end_cursor.filter(|_| contents.page_info.has_next_page);
            if after.is_none() {
                return Ok(items);
            }
        }
    }

    /// Who can open an item besides the people added by name: the level, and their role.
    pub async fn general_access(&self, item: &Item) -> Result<(String, Option<String>)> {
        let access = self.ask::<GeneralAccess>(general_access::Variables { item_id: item.id.clone() }).await?;
        let access = access.item_access.general_access;
        Ok((access.level, access.role))
    }

    pub async fn let_anyone_view(&self, item: &Item) -> Result<()> {
        let input = set_general_access::GeneralAccessInput {
            item_id: item.id.clone(),
            level: "PUBLIC".into(),
            role: Some("VIEWER".into()),
            no_download: None,
            expires_at: None,
        };
        self.ask::<SetGeneralAccess>(set_general_access::Variables { input }).await?;
        Ok(())
    }

    async fn ask<Q: GraphQLQuery>(&self, variables: Q::Variables) -> Result<Q::ResponseData> {
        let request = self.http.post(format!("{}/graphql", self.address)).bearer_auth(&self.token);
        let answer = request.json(&Q::build_query(variables)).send().await;
        let answer = answer.map_err(|e| Error::new(format!("{} can't be reached: {}", self.address, cause(&e))))?;
        let status = answer.status();
        if status == StatusCode::UNAUTHORIZED {
            return Err(Error::token_refused());
        }
        let answer: Response<Q::ResponseData> =
            answer.json().await.map_err(|_| Error::new(format!("{} gave an answer that makes no sense (HTTP {status})", self.address)))?;
        if let Some(e) = answer.errors.unwrap_or_default().into_iter().next() {
            return Err(refusal(&e.message, e.extensions));
        }
        answer.data.ok_or_else(|| Error::new("the server gave an empty answer"))
    }
}

fn refusal(message: &str, extensions: Option<HashMap<String, serde_json::Value>>) -> Error {
    match extensions.as_ref().and_then(|e| e.get("code")).and_then(|c| c.as_str()) {
        Some("UNAUTHENTICATED") => Error::token_refused(),
        Some("NOT_FOUND") => Error::not_found(message),
        _ => Error::new(message),
    }
}

/// The deepest reason, such as "Connection refused". The ones above it only repeat the address.
fn cause(e: &dyn std::error::Error) -> String {
    let mut deepest = e;
    while let Some(next) = deepest.source() {
        deepest = next;
    }
    deepest.to_string()
}
