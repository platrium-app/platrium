//! `platrium-desktop` is a small window, and an icon in the tray that opens it. It shows who is
//! signed in and what `platrium-agent` is doing.

#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod agent;
mod commands;
mod window;

use tauri::{Manager, WindowEvent};

fn main() {
    tauri::Builder::default()
        // Starting it again shows the window that is there.
        .plugin(tauri_plugin_single_instance::init(|app, _, _| window::show(app)))
        .manage(commands::http())
        .manage(commands::SigningIn::default())
        .manage(window::Popup::default())
        .invoke_handler(tauri::generate_handler![
            commands::accounts,
            commands::check_server,
            commands::sign_in,
            commands::cancel_sign_in,
            commands::sign_out,
            commands::request,
            commands::open_web,
            commands::open_folder,
            window::drag_window,
            window::close_window,
            agent::status,
            agent::start_agent,
        ])
        .setup(|app| {
            window::add_tray(app.handle())?;
            window::show(app.handle());
            Ok(())
        })
        .on_window_event(|window, event| match event {
            // It stays in the tray.
            WindowEvent::CloseRequested { api, .. } => {
                api.prevent_close();
                let _ = window.hide();
            }
            WindowEvent::Focused(false) => window::left(window.app_handle()),
            _ => {}
        })
        .run(tauri::generate_context!())
        .expect("the window can't be opened");
}
