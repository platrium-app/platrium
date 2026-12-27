//! What can be set, through the environment.

use std::str::FromStr;

pub struct Settings {
    /// Where the engine is, such as http://localhost:3000.
    pub engine_url: String,
    pub port: u16,
    /// Requests at once. More are refused, which bounds the memory.
    pub max_requests: usize,
    /// Chunks being fetched or stored at once, over all requests.
    pub max_transfers: usize,
    /// Chunks that each request holds ahead of its client.
    pub chunks_ahead: usize,
}

pub fn setting<T: FromStr>(name: &str, default: Option<T>) -> Result<T, String> {
    match std::env::var(name).ok().filter(|v| !v.is_empty()) {
        Some(value) => value.parse().map_err(|_| format!("{name} can't be {value:?}")),
        None => default.ok_or(format!("{name} is not set")),
    }
}

impl Settings {
    pub fn from_env() -> Result<Self, String> {
        let at_least_one = |name: &str, default: usize| match setting(name, Some(default)) {
            Ok(0) => Err(format!("{name} must be at least 1")),
            other => other,
        };
        Ok(Self {
            engine_url: setting("ENGINE_URL", None)?,
            port: setting("PORT", Some(3100))?,
            max_requests: at_least_one("MAX_REQUESTS", 100)?,
            max_transfers: at_least_one("MAX_TRANSFERS", 32)?,
            chunks_ahead: at_least_one("CHUNKS_AHEAD", 2)?,
        })
    }
}
