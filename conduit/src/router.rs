//! Puts the parts of Conduit together, and collects their OpenAPI.

use axum::{Router, middleware};
use utoipa::openapi::security::{ApiKey, ApiKeyValue, HttpAuthScheme, HttpBuilder, SecurityScheme};
use utoipa::{Modify, OpenApi, openapi};
use utoipa_axum::router::OpenApiRouter;
use utoipa_axum::routes;

use crate::settings::Settings;
use crate::shared::{Shared, admission};
use crate::{filetransfer, wopi};

#[derive(OpenApi)]
#[openapi(
    info(title = "Platrium Conduit", description = "Whole files over plain HTTP, for tools that can't put chunks together, and WOPI for editors."),
    servers((url = "http://localhost:3100")),
    security(("header" = []), ("query" = [])),
    modifiers(&Tokens),
)]
struct Description;

/// Adds the two ways to send a file token.
struct Tokens;

impl Modify for Tokens {
    fn modify(&self, api: &mut openapi::OpenApi) {
        api.info.license = None; // else it is an empty one
        let schemes = &mut api.components.get_or_insert_default().security_schemes;
        let bearer = HttpBuilder::new().scheme(HttpAuthScheme::Bearer).description(Some("A file token.")).build();
        schemes.insert("header".into(), SecurityScheme::Http(bearer).into());
        let query = ApiKeyValue::with_description("access_token", "A file token, for tools that can't send a header.");
        schemes.insert("query".into(), SecurityScheme::ApiKey(ApiKey::Query(query)).into());
    }
}

/// Whether Conduit runs
#[utoipa::path(get, path = "/health", tag = "Health", security(()), responses((status = 200, description = "It does.", body = String, example = "ok")))]
async fn health() -> &'static str {
    "ok"
}

fn routes() -> OpenApiRouter<Shared> {
    OpenApiRouter::with_openapi(Description::openapi()).merge(filetransfer::router()).merge(wopi::router())
}

pub fn router(settings: &Settings) -> Result<Router, String> {
    let shared = Shared::new(settings)?;
    let admission = middleware::from_fn_with_state(shared.clone(), admission::admit);
    Ok(routes().route_layer(admission).routes(routes!(health)).with_state(shared).into())
}

/// The description of everything that Conduit answers, which is committed as openapi.yaml.
pub fn openapi() -> String {
    routes().routes(routes!(health)).into_openapi().to_yaml().expect("it can be written")
}

#[cfg(test)]
mod tests {
    #[test]
    fn the_committed_description_is_current() {
        let committed = include_str!("../openapi.yaml");
        assert!(committed == super::openapi(), "run `npx nx openapi conduit`");
    }
}
