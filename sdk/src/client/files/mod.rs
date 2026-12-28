pub mod download;
#[cfg(not(target_arch = "wasm32"))]
pub mod locks;
pub mod upload;
#[cfg(all(test, not(target_arch = "wasm32")))]
mod engine_tests;
pub(crate) mod tree;
pub(crate) mod zip;

#[cfg(test)]
pub(crate) mod testutil;

pub use download::*;
#[cfg(not(target_arch = "wasm32"))]
pub use locks::*;
pub use upload::*;
#[cfg(not(target_arch = "wasm32"))]
pub use crate::xplat::file::{Descriptor, from_descriptor, into_descriptor};
pub use crate::net::transfers::NetTransferEvent;

use crate::net::manager::NetworkTransferManager;
use platrium_restapi::apis::configuration::Configuration;
use std::sync::Arc;

pub(crate) struct ApiInner {
    pub(crate) api_config: Arc<Configuration>,
    pub(crate) transfer_manager: Arc<NetworkTransferManager>,
    /// For chunks. It has no token.
    pub(crate) http_client: reqwest::Client,
}

#[cfg_attr(target_arch = "wasm32", wasm_bindgen::prelude::wasm_bindgen)]
#[derive(Clone, uniffi::Object)]
pub struct Api(Arc<ApiInner>);

impl Api {
    pub(crate) fn new(
        api_config: Arc<Configuration>,
        transfer_manager: Arc<NetworkTransferManager>,
        http_client: reqwest::Client,
    ) -> Self {
        Self(Arc::new(ApiInner {
            api_config,
            transfer_manager,
            http_client,
        }))
    }
}

#[cfg(not(target_arch = "wasm32"))]
#[uniffi::export(callback_interface)]
pub trait TransferEventListener: Send + Sync {
    fn on_event(&self, event: crate::net::transfers::NetTransferEvent);
}

#[cfg(not(target_arch = "wasm32"))]
#[uniffi::export]
impl Api {
    /// Subscribes to transfer events natively for Swift / Kotlin / C++. The listener is
    /// called until the subscription is cancelled; dropping the subscription does not stop it.
    pub fn on_transfer_event(&self, listener: Box<dyn TransferEventListener>) -> Arc<EventSubscription> {
        use tokio::sync::broadcast::error::RecvError;
        let mut rx = self.0.transfer_manager.subscribe_events();
        let cancel_token = tokio_util::sync::CancellationToken::new();
        let cancelled = cancel_token.clone();
        crate::xplat::runtime::get_runtime().spawn(async move {
            loop {
                tokio::select! {
                    _ = cancelled.cancelled() => break,
                    event = rx.recv() => match event {
                        Ok(event) => listener.on_event(event),
                        // A slow listener misses events, it doesn't lose the subscription.
                        Err(RecvError::Lagged(_)) => continue,
                        Err(RecvError::Closed) => break,
                    },
                }
            }
        });
        Arc::new(EventSubscription { cancel_token })
    }
}

/// A listener registered with `on_transfer_event`.
#[cfg(not(target_arch = "wasm32"))]
#[derive(uniffi::Object)]
pub struct EventSubscription {
    cancel_token: tokio_util::sync::CancellationToken,
}

#[cfg(not(target_arch = "wasm32"))]
#[uniffi::export]
impl EventSubscription {
    /// Stops the listener.
    pub fn cancel(&self) {
        self.cancel_token.cancel();
    }
}

#[cfg(target_arch = "wasm32")]
#[wasm_bindgen::prelude::wasm_bindgen]
pub struct TransferSubscription {
    cancel_token: tokio_util::sync::CancellationToken,
}

#[cfg(target_arch = "wasm32")]
#[wasm_bindgen::prelude::wasm_bindgen]
impl TransferSubscription {
    #[wasm_bindgen(js_name = unsubscribe)]
    pub fn unsubscribe(&self) {
        self.cancel_token.cancel();
    }
}

#[cfg(target_arch = "wasm32")]
#[wasm_bindgen::prelude::wasm_bindgen]
impl Api {
    /// Listens to transfer events specifically for files with cleanup handle.
    #[wasm_bindgen(js_name = onTransferEvent)]
    pub fn on_transfer_event(&self, callback: js_sys::Function) -> TransferSubscription {
        let mut rx = self.0.transfer_manager.subscribe_events();
        let cancel_token = tokio_util::sync::CancellationToken::new();
        let token_clone = cancel_token.clone();

        wasm_bindgen_futures::spawn_local(async move {
            loop {
                tokio::select! {
                    _ = token_clone.cancelled() => {
                        break;
                    }
                    res = rx.recv() => {
                        match res {
                            Ok(event) => {
                                if let Ok(js_val) = serde_wasm_bindgen::to_value(&event) {
                                    let _ = callback.call1(&js_sys::global(), &js_val);
                                }
                            }
                            Err(tokio::sync::broadcast::error::RecvError::Closed) => break,
                            Err(tokio::sync::broadcast::error::RecvError::Lagged(_)) => continue,
                        }
                    }
                }
            }
        });

        TransferSubscription { cancel_token }
    }
}
