//! What the page can ask for. It never gets a token: requests to a server go through here, and only
//! those that the page needs.

use std::sync::Mutex;
use std::time::Duration;

use anyhow::{Context, Result, bail};
use platrium::accounts::{Account, Accounts};
use platrium::{signin, status};
use reqwest::{Client, Method};
use serde::Serialize;
use tauri::async_runtime::JoinHandle;
use tauri::{AppHandle, State};

use crate::window;

type Answer<T> = std::result::Result<T, String>;

fn readable(e: anyhow::Error) -> String {
    format!("{e:#}")
}

#[derive(Serialize)]
pub struct Person {
    key: String,
    server: String,
    email: String,
}

impl From<Account> for Person {
    fn from(account: Account) -> Self {
        Self { key: account.key(), server: account.server, email: account.email }
    }
}

fn account(key: &str) -> Result<Account> {
    Accounts::open()?.all()?.into_iter().find(|a| a.key() == key).context("this account is not signed in any more")
}

#[tauri::command(async)]
pub fn accounts() -> Answer<Vec<Person>> {
    let all = Accounts::open().and_then(|accounts| accounts.all()).map_err(readable)?;
    Ok(all.into_iter().map(Person::from).collect())
}

#[derive(Serialize)]
pub struct Address {
    server: String,
    is_open_to_others: bool,
}

#[tauri::command]
pub fn check_server(typed: &str) -> Answer<Address> {
    let server = signin::server_address(typed).map_err(readable)?;
    Ok(Address { is_open_to_others: signin::is_open_to_others(&server), server })
}

#[derive(Default)]
pub struct SigningIn(Mutex<Option<JoinHandle<()>>>);

impl SigningIn {
    fn replace(&self, next: Option<JoinHandle<()>>) {
        if let Some(earlier) = std::mem::replace(&mut *self.0.lock().expect("sign-in lock"), next) {
            earlier.abort();
        }
    }
}

/// Opens the browser and waits for the user. Returns nothing if they gave up.
#[tauri::command]
pub async fn sign_in(app: AppHandle, signing_in: State<'_, SigningIn>, server: String) -> Answer<Option<Person>> {
    let (sender, receiver) = tokio::sync::oneshot::channel();
    signing_in.replace(Some(tauri::async_runtime::spawn(async move {
        let done = async {
            let token = signin::in_browser(&server, true, |_| {}).await?;
            // An older token that is still valid can be removed in the list of devices.
            Ok(signin::save(server, token).await?.0)
        };
        let _ = sender.send(done.await);
    })));
    match receiver.await {
        Ok(done) => {
            window::show(&app);
            done.map(|account| Some(account.into())).map_err(readable)
        }
        Err(_) => Ok(None),
    }
}

#[tauri::command]
pub fn cancel_sign_in(signing_in: State<'_, SigningIn>) {
    signing_in.replace(None);
}

/// The account is gone from here even if its token still works. Returns why it does.
#[tauri::command]
pub async fn sign_out(key: String) -> Answer<Option<String>> {
    let remove = || {
        let account = account(&key)?;
        Accounts::open()?.remove(&account)?;
        Ok(account)
    };
    Ok(remove().map_err(readable)?.end_token().await.err().map(readable))
}

pub fn http() -> Client {
    // Elsewhere the token has no business.
    let client = Client::builder().redirect(reqwest::redirect::Policy::none()).timeout(Duration::from_secs(30));
    client.build().expect("TLS is there")
}

/// A request to the server of an account. Returns the status and the text of the answer.
#[tauri::command]
pub async fn request(http: State<'_, Client>, key: String, method: String, path: String, body: Option<String>) -> Answer<(u16, String)> {
    let send = async {
        if !is_allowed(&method, &path) {
            bail!("{method} {path} is not for this window");
        }
        let account = account(&key)?;
        let mut request = http.request(Method::from_bytes(method.as_bytes())?, account.server + &path).bearer_auth(account.token);
        if let Some(body) = body {
            request = request.header("Content-Type", "application/json").body(body);
        }
        let answer = request.send().await.context("the server can't be reached")?;
        Ok((answer.status().as_u16(), answer.text().await?))
    };
    send.await.map_err(readable)
}

fn is_allowed(method: &str, path: &str) -> bool {
    let is_id = |id: &str| !id.is_empty() && id.bytes().all(|b| b.is_ascii_alphanumeric() || b"-_".contains(&b));
    let client = path.strip_prefix("/api/auth/clients/");
    match method {
        "GET" => path == "/api/auth/clients",
        "POST" => path == "/graphql" || client.and_then(|c| c.strip_suffix("/test_push")).is_some_and(is_id),
        "DELETE" => client.is_some_and(is_id),
        _ => false,
    }
}

/// Opens a page of the web app in the browser.
#[tauri::command(async)]
pub fn open_web(key: &str, path: &str) -> Answer<()> {
    let open = || {
        if !path.starts_with('/') {
            bail!("{path} is not a page");
        }
        Ok(open::that_detached(account(key)?.server + path)?)
    };
    open().map_err(readable)
}

/// Opens the folder with the files of an account.
#[tauri::command(async)]
pub fn open_folder(key: &str) -> Answer<()> {
    let open = || {
        let status = status::read().context("your files are not shown right now")?;
        let account = status.accounts.iter().find(|a| a.key == key).context("the files of this account are not there yet")?;
        Ok(open::that_detached(status.mount.join(&account.folder))?)
    };
    open().map_err(readable)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_some_requests_are_for_the_window() {
        for (method, path) in [("POST", "/graphql"), ("GET", "/api/auth/clients"), ("DELETE", "/api/auth/clients/a-B_1"), ("POST", "/api/auth/clients/a/test_push")] {
            assert!(is_allowed(method, path), "{method} {path}");
        }
        for (method, path) in [
            ("GET", "/graphql"),
            ("POST", "/api/auth/clients"),
            ("GET", "/api/auth/clients/a"),
            ("DELETE", "/api/auth/clients/"),
            ("DELETE", "/api/auth/clients/../me"),
            ("DELETE", "/api/auth/clients/a?b"),
            ("POST", ".evil.example/graphql"),
        ] {
            assert!(!is_allowed(method, path), "{method} {path}");
        }
    }
}
