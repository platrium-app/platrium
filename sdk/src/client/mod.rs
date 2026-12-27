#[cfg(not(target_arch = "wasm32"))]
pub mod auth;
pub mod files;

use crate::net::manager::NetworkTransferManager;
pub use crate::net::manager::Limits;
use crate::xplat;
use platrium_restapi::apis::configuration::Configuration;
use std::sync::Arc;

struct PlatriumClientInner {
    #[allow(dead_code)]
    api_config: Arc<Configuration>,
    transfer_manager: Arc<NetworkTransferManager>,
    http_client: reqwest::Client,
}

/// The main entrypoint for the Platrium SDK
#[cfg_attr(target_arch = "wasm32", wasm_bindgen::prelude::wasm_bindgen)]
#[derive(Clone, uniffi::Object)]
pub struct PlatriumClient(Arc<PlatriumClientInner>);

impl PlatriumClient {
    fn make_files_api(&self) -> files::Api {
        files::Api::new(
            self.0.api_config.clone(),
            self.0.transfer_manager.clone(),
            self.0.http_client.clone(),
        )
    }
}

/// Android's own certificate check has to be set up through Java before it can be
/// used, and panics otherwise. The API client uses Mozilla's root certificates
/// there instead, as the chunk transfers do everywhere.
#[cfg(target_os = "android")]
fn root_certificates() -> Vec<api_reqwest::Certificate> {
    webpki_root_certs::TLS_SERVER_ROOT_CERTS
        .iter()
        .filter_map(|der| api_reqwest::Certificate::from_der(der).ok())
        .collect()
}

/// The token goes with every call of the API, and nowhere else.
fn check_token(token: &str) -> Result<String, crate::errors::PlatriumError> {
    reqwest::header::HeaderValue::from_str(token).map_err(|e| crate::errors::PlatriumError::InternalError(e.to_string()))?;
    Ok(token.to_string())
}

fn api_configuration(base_url: &str, bearer_token: Option<&str>) -> Result<Configuration, crate::errors::PlatriumError> {
    let mut api_config = Configuration::new();
    api_config.base_path = base_url.to_string();
    api_config.bearer_access_token = bearer_token.map(check_token).transpose()?;
    #[cfg(target_os = "android")]
    {
        api_config.client = platrium_restapi::apis::configuration::Client::builder()
            .tls_certs_only(root_certificates())
            .build()
            .map_err(|e| crate::errors::PlatriumError::InternalError(e.to_string()))?;
    }
    Ok(api_config)
}

/// What the clients of an app share.
fn shared_transfer_manager() -> Arc<NetworkTransferManager> {
    static MANAGER: std::sync::OnceLock<Arc<NetworkTransferManager>> = std::sync::OnceLock::new();
    MANAGER.get_or_init(|| Arc::new(NetworkTransferManager::new(Limits::default()))).clone()
}

#[cfg_attr(not(target_arch = "wasm32"), uniffi::export)]
#[cfg_attr(target_arch = "wasm32", wasm_bindgen::prelude::wasm_bindgen)]
impl PlatriumClient {
    /// Creates a new Platrium SDK Client
    #[cfg_attr(not(target_arch = "wasm32"), uniffi::constructor)]
    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(constructor))]
    pub fn new(base_url: &str) -> Result<PlatriumClient, crate::errors::PlatriumError> {
        Self::build(base_url, None, shared_transfer_manager())
    }

    /// Access the Files API module
    #[cfg_attr(target_arch = "wasm32", wasm_bindgen(js_name = files))]
    pub fn files(&self) -> files::Api {
        self.make_files_api()
    }
}

impl PlatriumClient {
    fn build(base_url: &str, bearer_token: Option<&str>, transfer_manager: Arc<NetworkTransferManager>) -> Result<PlatriumClient, crate::errors::PlatriumError> {
        /* Initialize Cross Platform Logging */
        xplat::logging::init_xplat_logging();

        // Plain, synchronous setup: it needs no runtime, so a client can be made from async code too.
        Ok(Self(Arc::new(PlatriumClientInner {
            api_config: Arc::new(api_configuration(base_url, bearer_token)?),
            transfer_manager,
            http_client: reqwest::Client::new(),
        })))
    }
}

/// Native-only constructors. Browsers authenticate with their session cookie,
/// so the WASM build has no token variant.
#[cfg(not(target_arch = "wasm32"))]
#[uniffi::export]
impl PlatriumClient {
    /// Creates a client that authenticates every request with a bearer token
    /// obtained from the sign-in flow (`/auth/authorize` then `/auth/token`).
    #[uniffi::constructor]
    pub fn with_token(base_url: &str, token: &str) -> Result<PlatriumClient, crate::errors::PlatriumError> {
        Self::build(base_url, Some(token), shared_transfer_manager())
    }
}

/// For Rust programs that act for many people at once.
#[cfg(not(target_arch = "wasm32"))]
impl PlatriumClient {
    /// Creates a client without a token and with limits of its own.
    pub fn with_limits(base_url: &str, limits: Limits) -> Result<PlatriumClient, crate::errors::PlatriumError> {
        Self::build(base_url, None, Arc::new(NetworkTransferManager::new(limits)))
    }

    /// The same client for another token. It shares the connections and the limits, and nothing else.
    /// `headers` go with every call of the engine, and storage doesn't get them.
    pub fn for_token(&self, token: &str, headers: &[(&'static str, &str)]) -> Result<PlatriumClient, crate::errors::PlatriumError> {
        let mut api_config = (*self.0.api_config).clone();
        for (name, value) in headers {
            if let Ok(value) = value.parse() {
                api_config.headers.insert(*name, value);
            }
        }
        api_config.bearer_access_token = Some(check_token(token)?);
        Ok(Self(Arc::new(PlatriumClientInner {
            api_config: Arc::new(api_config),
            transfer_manager: self.0.transfer_manager.clone(),
            http_client: self.0.http_client.clone(),
        })))
    }
}

#[cfg(not(target_arch = "wasm32"))]
#[uniffi::export]
impl PlatriumClient {
    /// Access the authentication API: exchanging a sign-in code for a token
    /// and asking who the current token belongs to.
    pub fn auth(&self) -> auth::AuthApi {
        auth::AuthApi::new(self.0.api_config.clone())
    }
}
