//! A connection to the server that stays open, for live updates. The page can't have one itself: it
//! would need the token.

use std::collections::HashMap;
use std::sync::Mutex;
use std::sync::atomic::{AtomicU32, Ordering};

use anyhow::Result;
use futures::{SinkExt, StreamExt};
use serde::Serialize;
use tauri::State;
use tauri::http::HeaderValue;
use tauri::http::header::{AUTHORIZATION, SEC_WEBSOCKET_PROTOCOL};
use tauri::ipc::Channel;
use tokio::sync::mpsc::{UnboundedSender, unbounded_channel};
use tokio_tungstenite::tungstenite::Message;
use tokio_tungstenite::tungstenite::client::IntoClientRequest;

use crate::session::{Current, Session};

const PROTOCOL: &str = "graphql-transport-ws";

#[derive(Serialize)]
#[serde(rename_all = "lowercase")]
pub enum Event {
    Open,
    Text(String),
    /// With the code that says why.
    Closed(u16),
}

/// What sends into each connection. Dropping it closes the connection.
#[derive(Default)]
pub struct Sockets {
    next: AtomicU32,
    open: Mutex<HashMap<u32, UnboundedSender<String>>>,
}

#[tauri::command]
pub async fn socket_open(current: State<'_, Current>, sockets: State<'_, Sockets>, events: Channel<Event>) -> Result<u32, String> {
    let session = current.get().map_err(|e| e.to_string())?;
    let id = sockets.next.fetch_add(1, Ordering::Relaxed);
    let (sender, mut texts) = unbounded_channel::<String>();
    sockets.open.lock().expect("sockets lock").insert(id, sender);
    tauri::async_runtime::spawn(async move {
        let run = async {
            let mut socket = connect(&session).await?;
            events.send(Event::Open)?;
            loop {
                tokio::select! {
                    text = texts.recv() => match text {
                        Some(text) => socket.send(Message::text(text)).await?,
                        None => {
                            socket.close(None).await?;
                            return anyhow::Ok(1000);
                        }
                    },
                    message = socket.next() => match message {
                        Some(Ok(Message::Text(text))) => events.send(Event::Text(text.to_string()))?,
                        Some(Ok(Message::Close(why))) => return Ok(why.map_or(1005, |why| why.code.into())),
                        Some(Ok(_)) => {}
                        Some(Err(e)) => return Err(e.into()),
                        None => return Ok(1006),
                    },
                }
            }
        };
        let code = run.await.unwrap_or(1006);
        let _ = events.send(Event::Closed(code));
    });
    Ok(id)
}

type Socket = tokio_tungstenite::WebSocketStream<tokio_tungstenite::MaybeTlsStream<tokio::net::TcpStream>>;

async fn connect(session: &Session) -> Result<Socket> {
    // http becomes ws, and https wss.
    let mut request = format!("ws{}/graphql", session.account.server.trim_start_matches("http")).into_client_request()?;
    let headers = request.headers_mut();
    headers.insert(AUTHORIZATION, HeaderValue::from_str(&format!("Bearer {}", session.account.token))?);
    headers.insert(SEC_WEBSOCKET_PROTOCOL, HeaderValue::from_static(PROTOCOL));
    Ok(tokio_tungstenite::connect_async(request).await?.0)
}

#[tauri::command]
pub fn socket_send(sockets: State<'_, Sockets>, id: u32, text: String) {
    if let Some(socket) = sockets.open.lock().expect("sockets lock").get(&id) {
        let _ = socket.send(text);
    }
}

#[tauri::command]
pub fn socket_close(sockets: State<'_, Sockets>, id: u32) {
    sockets.open.lock().expect("sockets lock").remove(&id);
}
