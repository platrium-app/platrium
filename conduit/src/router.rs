//! Puts the parts of Conduit together.

use axum::routing::get;
use axum::{Router, middleware};

use crate::filetransfer;
use crate::settings::Settings;
use crate::shared::{Shared, admission};

pub fn router(settings: &Settings) -> Result<Router, String> {
    let shared = Shared::new(settings)?;
    let admission = middleware::from_fn_with_state(shared.clone(), admission::admit);
    Ok(filetransfer::router().route_layer(admission).route("/health", get("ok")).with_state(shared))
}
