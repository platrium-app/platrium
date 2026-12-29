//! `platrium-desktop` shows the pages of the web app in a window of its own, together with what
//! `platrium-agent` is doing on this computer.

#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod agent;
mod commands;
mod items;
mod programs;
mod session;
mod site;
mod socket;
mod window;

use platrium::accounts::Accounts;
use tauri::WindowEvent;

fn main() {
    // On Linux this happens for everybody who uses the computer, also for those without an account.
    let accounts = Accounts::open().and_then(|accounts| accounts.all());
    if cfg!(target_os = "linux") && window::is_login() && accounts.is_ok_and(|all| all.is_empty()) {
        return;
    }
    tauri::Builder::default()
        // Starting it again shows the window that is there.
        .plugin(tauri_plugin_single_instance::init(|app, args, _| {
            if !args.iter().any(|arg| arg == window::LOGIN) {
                window::show(app);
            }
        }))
        .plugin(tauri_plugin_dialog::init())
        .register_asynchronous_uri_scheme_protocol(site::SCHEME, |context, request, responder| {
            let app = context.app_handle().clone();
            tauri::async_runtime::spawn(async move { responder.respond(site::answer(app, request).await) });
        })
        .manage(session::Current::default())
        .manage(socket::Sockets::default())
        .manage(commands::SigningIn::default())
        .invoke_handler(tauri::generate_handler![
            commands::accounts,
            commands::check_server,
            commands::sign_in,
            commands::cancel_sign_in,
            commands::sign_out,
            commands::choose,
            commands::open_web,
            commands::about,
            items::open_item,
            items::open_folder,
            items::keep,
            items::read_lists,
            items::save_lists,
            items::follow_transfers,
            items::cancel_transfer,
            items::upload,
            socket::socket_open,
            socket::socket_send,
            socket::socket_close,
            window::set_title,
            agent::status,
            agent::start_agent,
        ])
        .setup(|app| {
            // The page starts it too, but only once the server has answered.
            if window::is_login() {
                tauri::async_runtime::spawn(agent::start_agent());
            }
            Ok(window::open(app.handle())?)
        })
        .on_window_event(|window, event| {
            // It stays in the tray.
            if let WindowEvent::CloseRequested { api, .. } = event {
                api.prevent_close();
                let _ = window.hide();
            }
        })
        .run(tauri::generate_context!())
        .expect("the window can't be opened");
}
