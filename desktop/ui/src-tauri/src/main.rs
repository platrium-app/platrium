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

use tauri::WindowEvent;

fn main() {
    tauri::Builder::default()
        // Starting it again shows the window that is there.
        .plugin(tauri_plugin_single_instance::init(|app, _, _| window::show(app)))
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
        .setup(|app| Ok(window::open(app.handle())?))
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
