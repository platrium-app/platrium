//! The window and the icon in the tray that opens it. Closing the window only hides it.

use tauri::menu::{Menu, MenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::webview::NewWindowResponse;
use tauri::{AppHandle, Manager, Result, WebviewUrl, WebviewWindow, WebviewWindowBuilder};

use crate::site;

/// What the packages for Linux and the installer for Windows start us with when the user signs in to the computer.
pub const LOGIN: &str = "--login";

pub fn open(app: &AppHandle) -> Result<()> {
    WebviewWindowBuilder::new(app, "main", WebviewUrl::CustomProtocol(site::ADDRESS.parse().expect("it is an address")))
        .title("Platrium")
        .icon(app.default_window_icon().expect("it has an icon").clone())?
        .inner_size(1100.0, 720.0)
        .min_inner_size(360.0, 480.0)
        .center()
        .visible(!is_login())
        // Links lead to the browser.
        .on_new_window(|address, _| {
            if matches!(address.scheme(), "http" | "https" | "mailto") {
                let _ = open::that_detached(address.as_str());
            }
            NewWindowResponse::Deny
        })
        .build()?;
    let open = MenuItem::with_id(app, "open", "Open Platrium", true, None::<&str>)?;
    let quit = MenuItem::with_id(app, "quit", "Quit", true, None::<&str>)?;
    TrayIconBuilder::new()
        .icon(app.default_window_icon().expect("it has an icon").clone())
        .tooltip("Platrium")
        .menu(&Menu::with_items(app, &[&open, &quit])?)
        // Linux doesn't tell about clicks, so there is the menu.
        .show_menu_on_left_click(false)
        .on_menu_event(|app, event| match event.id().as_ref() {
            "open" => show(app),
            _ => app.exit(0),
        })
        .on_tray_icon_event(|tray, event| {
            if let TrayIconEvent::Click { button: MouseButton::Left, button_state: MouseButtonState::Up, .. } = event {
                show(tray.app_handle());
            }
        })
        .build(app)?;
    Ok(())
}

/// Whether the system started us because the user signed in to the computer. Then there is only the
/// icon in the tray.
#[cfg(windows)]
pub fn is_login() -> bool {
    use windows::ApplicationModel::{Activation::ActivationKind, AppInstance};
    // An error if we were not installed as a package.
    let kind = AppInstance::GetActivatedEventArgs().and_then(|why| why.Kind());
    kind.is_ok_and(|kind| kind == ActivationKind::StartupTask) || has_login()
}

#[cfg(not(windows))]
pub fn is_login() -> bool {
    has_login()
}

fn has_login() -> bool {
    std::env::args().any(|arg| arg == LOGIN)
}

pub fn show(app: &AppHandle) {
    let window = app.get_webview_window("main").expect("the window is only hidden");
    let _ = window.unminimize();
    let _ = window.show();
    let _ = window.set_focus();
}

#[tauri::command]
pub fn set_title(window: WebviewWindow, title: &str) {
    let _ = window.set_title(title);
}
