//! The account whose files the window shows.

use std::sync::{Arc, Mutex};
use std::time::Duration;

use anyhow::{Context, Result};
use platrium::accounts::Account;
use platrium_sdk::client::PlatriumClient;
use platrium_sdk::client::files::DownloadSession;
use reqwest::Client;

pub struct Session {
    pub account: Account,
    pub sdk: Arc<PlatriumClient>,
    /// For what the page asks.
    pub http: Client,
    /// The file that was read last, by its ID. A preview reads it in several parts.
    pub reading: Mutex<Option<(String, Arc<DownloadSession>)>>,
}

impl Session {
    pub fn new(account: Account) -> Result<Self> {
        let sdk = PlatriumClient::with_token(&format!("{}/api", account.server), &account.token)?;
        // Elsewhere the token has no business.
        let http = Client::builder().redirect(reqwest::redirect::Policy::none()).connect_timeout(Duration::from_secs(5)).timeout(Duration::from_secs(30));
        Ok(Self { account, sdk: Arc::new(sdk), http: http.build()?, reading: Mutex::default() })
    }
}

#[derive(Default)]
pub struct Current(Mutex<Option<Arc<Session>>>);

impl Current {
    pub fn get(&self) -> Result<Arc<Session>> {
        self.0.lock().expect("session lock").clone().context("nobody is signed in")
    }

    /// Nothing once nobody is signed in any more.
    pub fn set(&self, session: Option<Session>) {
        *self.0.lock().expect("session lock") = session.map(Arc::new);
    }
}
