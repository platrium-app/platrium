//! Opens files in other programs, as the file manager of the system does.

use std::path::PathBuf;

use anyhow::Result;
use tauri::AppHandle;

/// Opens a file with the program for its type. If there is none, or with `choose`, the user is asked.
#[cfg(target_os = "linux")]
pub async fn open(app: &AppHandle, file: PathBuf, choose: bool) -> Result<()> {
    use gtk::gio::prelude::AppInfoExt;
    use gtk::prelude::{AppChooserExt, DialogExt, GtkWindowExt, WidgetExt};
    use gtk::{AppChooserDialog, DialogFlags, ResponseType, gio};
    use tauri::Manager;

    let start = move |app: &AppHandle| -> Result<()> {
        let (kind, _) = gio::functions::content_type_guess(Some(&file), None::<&[u8]>);
        let files = [gio::File::for_path(&file)];
        let default = gio::AppInfo::default_for_type(&kind, false).filter(|_| !choose);
        if let Some(program) = default {
            return Ok(program.launch(&files, gio::AppLaunchContext::NONE)?);
        }
        let parent = app.get_webview_window("main").and_then(|window| window.gtk_window().ok());
        let dialog = AppChooserDialog::new(parent.as_ref(), DialogFlags::MODAL, &files[0]);
        dialog.connect_response(move |dialog, response| {
            if let (ResponseType::Ok, Some(program)) = (response, dialog.app_info()) {
                // So it is the one for this type, if there is no other.
                let _ = program.set_as_last_used_for_type(&kind);
                if let Err(e) = program.launch(&files, gio::AppLaunchContext::NONE) {
                    eprintln!("{} can't be started: {e}", program.name());
                }
            }
            dialog.close();
        });
        dialog.show();
        Ok(())
    };
    // GTK only works there.
    let (done, answer) = tokio::sync::oneshot::channel();
    let handle = app.clone();
    app.run_on_main_thread(move || {
        let _ = done.send(start(&handle));
    })?;
    answer.await?
}

/// Windows asks by itself if there is no program for the type.
#[cfg(not(target_os = "linux"))]
pub async fn open(_: &AppHandle, file: PathBuf, choose: bool) -> Result<()> {
    if choose && cfg!(windows) {
        std::process::Command::new("rundll32.exe").arg("shell32.dll,OpenAs_RunDLL").arg(file).spawn()?;
        return Ok(());
    }
    Ok(open::that_detached(file)?)
}
