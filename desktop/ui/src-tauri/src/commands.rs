//! Accounts, for the page. It never gets a token.

use std::sync::Mutex;

use anyhow::{Context, Result, bail};
use platrium::accounts::{Account, Accounts};
use platrium::signin;
use serde::Serialize;
use tauri::async_runtime::JoinHandle;
use tauri::{AppHandle, State};

use crate::session::{Current, Session};
use crate::window;

pub type Answer<T> = std::result::Result<T, String>;

pub fn readable(e: anyhow::Error) -> String {
    format!("{e:#}")
}

#[derive(Serialize)]
pub struct Person {
    key: String,
    server: String,
    email: String,
    user_id: String,
}

impl From<Account> for Person {
    fn from(account: Account) -> Self {
        Self { key: account.key(), server: account.server, email: account.email, user_id: account.user_id }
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
pub async fn sign_out(session: State<'_, Current>, key: String) -> Answer<Option<String>> {
    // Before its folder goes, so that the page puts nothing there again.
    session.set(None);
    let remove = || {
        let account = account(&key)?;
        Accounts::open()?.remove(&account)?;
        Ok(account)
    };
    Ok(remove().map_err(readable)?.end_token().await.err().map(readable))
}

/// From now on, the page shows the files of this account.
#[tauri::command]
pub fn choose(session: State<'_, Current>, key: &str) -> Answer<()> {
    session.set(Some(account(key).and_then(Session::new).map_err(readable)?));
    Ok(())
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

#[derive(Serialize)]
pub struct About {
    version: String,
    system: String,
}

#[tauri::command(async)]
pub fn about(app: AppHandle) -> About {
    let info = os_info::get();
    let system = format!("{} {} ({})", info.os_type(), info.version(), std::env::consts::ARCH);
    About { version: app.package_info().version.to_string(), system }
}
