//! Signing in with the browser. The server sends it back to an address on this computer, with a
//! code that only this program can trade for a token.

use anyhow::{Context, Result, bail};
use base64::{Engine, engine::general_purpose::URL_SAFE_NO_PAD};
use platrium_sdk::client::PlatriumClient;
use platrium_sdk::errors::PlatriumError;
use sha2::{Digest, Sha256};
use tokio::io::{AsyncBufReadExt, AsyncReadExt, AsyncWriteExt, BufReader};
use tokio::net::{TcpListener, TcpStream};
use url::{Host, Url};

use crate::accounts::{Account, Accounts};

/// Longer than any address that the server sends the browser back to.
const LONGEST_REQUEST: u64 = 16 * 1024;

/// The part of an address that says which server it is. People paste links to any page.
pub fn server_address(typed: &str) -> Result<String> {
    let typed = typed.trim();
    let whole = if typed.contains("://") { typed.to_string() } else { format!("https://{typed}") };
    match Url::parse(&whole) {
        Ok(url) if matches!(url.scheme(), "http" | "https") => Ok(url.origin().ascii_serialization()),
        _ => bail!("{typed:?} is not the address of a server"),
    }
}

/// Whether what is sent to the server crosses a network in the clear.
pub fn is_open_to_others(server: &str) -> bool {
    Url::parse(server).is_ok_and(|url| {
        url.scheme() == "http"
            && match url.host() {
                Some(Host::Domain(name)) => name != "localhost",
                Some(Host::Ipv4(ip)) => !ip.is_loopback(),
                Some(Host::Ipv6(ip)) => !ip.is_loopback(),
                None => true,
            }
    })
}

/// Returns a token for whoever signs in and agrees. `show` gets the address of the page, in case no
/// browser opens.
pub async fn in_browser(server: &str, open: bool, show: impl Fn(&str)) -> Result<String> {
    let listener = TcpListener::bind("127.0.0.1:0").await?;
    let (verifier, state) = (random()?, random()?);
    let page = page(server, listener.local_addr()?.port(), &verifier, &state)?;
    show(page.as_str());
    if open {
        let _ = open::that_detached(page.as_str());
    }

    let code = wait_for_code(&listener, &state).await?;
    match PlatriumClient::new(&format!("{server}/api"))?.auth().exchange_code(code, verifier).await {
        Err(PlatriumError::BadRequest(_)) => bail!("the sign-in expired or was used already, please try again"),
        grant => Ok(grant?.token),
    }
}

/// Remembers who a token belongs to. An older token of theirs ends, and why it doesn't is the second
/// thing returned.
pub async fn save(server: String, token: String) -> Result<(Account, Option<String>)> {
    let me = PlatriumClient::with_token(&format!("{server}/api"), &token)?.auth().me().await?;
    let account = Account { server, user_id: me.user_id, email: me.email, token };
    let replaced = Accounts::open()?.add(account.clone())?;
    let warning = match replaced.filter(|old| old.token != account.token) {
        Some(old) => old.end_token().await.err().map(|e| e.to_string()),
        None => None,
    };
    Ok((account, warning))
}

/// 256 random bits.
fn random() -> Result<String> {
    let mut bytes = [0; 32];
    getrandom::fill(&mut bytes)?;
    Ok(URL_SAFE_NO_PAD.encode(bytes))
}

fn page(server: &str, port: u16, verifier: &str, state: &str) -> Result<Url> {
    let name = gethostname::gethostname().to_string_lossy().into_owned();
    let parameters = [
        ("redirect_uri", format!("http://127.0.0.1:{port}/callback")),
        ("code_challenge", URL_SAFE_NO_PAD.encode(Sha256::digest(verifier))),
        ("state", state.into()),
        ("name", if name.is_empty() { "Computer".into() } else { name }),
        ("platform", std::env::consts::OS.to_uppercase()),
        ("app_version", env!("CARGO_PKG_VERSION").into()),
    ];
    Ok(Url::parse_with_params(&format!("{server}/authorize"), parameters)?)
}

/// Waits until the browser comes back. Any program and web page can send something here, so what
/// doesn't have our `state` is turned away.
async fn wait_for_code(listener: &TcpListener, state: &str) -> Result<String> {
    let (sender, mut receiver) = tokio::sync::mpsc::channel(1);
    loop {
        tokio::select! {
            Some(code) = receiver.recv() => return Ok(code),
            connection = listener.accept() => {
                // One that sends nothing doesn't hold up the others.
                let (sender, state) = (sender.clone(), state.to_string());
                let (connection, _) = connection?;
                tokio::spawn(async move {
                    if let Ok(Some(code)) = answer(connection, &state).await {
                        let _ = sender.send(code).await;
                    }
                });
            }
        }
    }
}

async fn answer(mut connection: TcpStream, state: &str) -> Result<Option<String>> {
    let (reader, mut writer) = connection.split();
    let mut lines = BufReader::new(reader.take(LONGEST_REQUEST)).lines();
    let request = lines.next_line().await?.context("no request")?;
    // Closing before the browser has sent everything would lose the answer.
    while lines.next_line().await?.is_some_and(|line| !line.is_empty()) {}

    let code = code_in(&request, state);
    let (status, text) = match code {
        Some(_) => ("200 OK", "You are signed in. You can close this window."),
        None => ("404 Not Found", "There is nothing here."),
    };
    let length = text.len();
    let head = format!("HTTP/1.1 {status}\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: {length}\r\nConnection: close\r\n\r\n");
    writer.write_all((head + text).as_bytes()).await?;
    Ok(code)
}

/// The code in the first line of a request, such as "GET /callback?code=abc&state=xyz HTTP/1.1".
fn code_in(request: &str, state: &str) -> Option<String> {
    let path = request.strip_prefix("GET ")?.split(' ').next()?;
    let url = Url::parse("http://127.0.0.1").ok()?.join(path).ok()?;
    let value = |name: &str| url.query_pairs().find(|(n, _)| n == name).map(|(_, v)| v.into_owned());
    (url.path() == "/callback" && value("state")? == state).then(|| value("code"))?
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn only_the_server_of_an_address_counts() {
        for typed in ["https://files.example.org", " files.example.org/ ", "https://files.example.org/folder/abc?x=1"] {
            assert_eq!(server_address(typed).unwrap(), "https://files.example.org");
        }
        assert_eq!(server_address("http://localhost:3000").unwrap(), "http://localhost:3000");
        for typed in ["", "ftp://files.example.org", "https://"] {
            assert!(server_address(typed).is_err(), "{typed:?}");
        }
    }

    #[test]
    fn only_a_network_can_listen() {
        assert!(is_open_to_others("http://files.example.org"));
        for server in ["https://files.example.org", "http://localhost:3000", "http://127.0.0.1", "http://[::1]:3000"] {
            assert!(!is_open_to_others(server), "{server}");
        }
    }

    #[test]
    fn a_code_needs_our_state() {
        assert_eq!(code_in("GET /callback?code=a%2Bb&state=s HTTP/1.1", "s").as_deref(), Some("a+b"));
        for request in [
            "GET /callback?code=a&state=other HTTP/1.1",
            "GET /callback?code=a HTTP/1.1",
            "GET /callback?state=s HTTP/1.1",
            "GET /favicon.ico?code=a&state=s HTTP/1.1",
            "POST /callback?code=a&state=s HTTP/1.1",
            "",
        ] {
            assert_eq!(code_in(request, "s"), None, "{request}");
        }
    }

    #[tokio::test]
    async fn others_dont_disturb() {
        let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = listener.local_addr().unwrap();
        let waiting = tokio::spawn(async move { wait_for_code(&listener, "s").await });
        let ask = async |request: &str| {
            let mut connection = TcpStream::connect(address).await.unwrap();
            connection.write_all(request.as_bytes()).await.unwrap();
            let mut answer = String::new();
            connection.read_to_string(&mut answer).await.unwrap();
            answer
        };

        let _silent = TcpStream::connect(address).await.unwrap();
        assert!(ask("GET /callback?code=evil&state=x HTTP/1.1\r\n\r\n").await.starts_with("HTTP/1.1 404"));
        assert!(ask("GET /callback?code=good&state=s HTTP/1.1\r\nHost: a\r\n\r\n").await.contains("signed in"));
        assert_eq!(waiting.await.unwrap().unwrap(), "good");
    }
}
