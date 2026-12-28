//! The window and the icon in the tray. A click on the icon opens the window next to it, until the
//! user clicks somewhere else. Opened in any other way, it is a window like others.
//!
//! The page draws the bar at its top, so that it looks right in both cases.
//!
//! Linux doesn't tell about clicks on the icon, so its menu can open the window too.

use std::sync::Mutex;
use std::time::{Duration, Instant};

use tauri::menu::{Menu, MenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Manager, PhysicalPosition, Rect, Result, WebviewWindow};

#[derive(Default)]
pub struct Popup(Mutex<State>);

#[derive(Default)]
struct State {
    is_open: bool,
    /// When it was hidden because the user clicked somewhere else.
    left: Option<Instant>,
}

pub fn add_tray(app: &AppHandle) -> Result<()> {
    let open = MenuItem::with_id(app, "open", "Open Platrium", true, None::<&str>)?;
    let quit = MenuItem::with_id(app, "quit", "Quit", true, None::<&str>)?;
    TrayIconBuilder::new()
        .icon(app.default_window_icon().expect("it has an icon").clone())
        .tooltip("Platrium")
        .menu(&Menu::with_items(app, &[&open, &quit])?)
        .show_menu_on_left_click(false)
        .on_menu_event(|app, event| match event.id().as_ref() {
            "open" => show(app),
            _ => app.exit(0),
        })
        .on_tray_icon_event(|tray, event| {
            if let TrayIconEvent::Click { button: MouseButton::Left, button_state: MouseButtonState::Up, rect, .. } = event {
                pop_up(tray.app_handle(), rect);
            }
        })
        .build(app)?;
    Ok(())
}

fn window(app: &AppHandle) -> WebviewWindow {
    app.get_webview_window("main").expect("the window is only hidden")
}

pub fn show(app: &AppHandle) {
    app.state::<Popup>().0.lock().expect("popup lock").is_open = false;
    let window = window(app);
    let _ = window.unminimize();
    let _ = window.show();
    let _ = window.set_focus();
}

#[tauri::command]
pub fn drag_window(window: WebviewWindow) {
    let _ = window.start_dragging();
}

/// It stays in the tray.
#[tauri::command]
pub fn close_window(window: WebviewWindow) {
    let _ = window.hide();
}

/// The window lost the focus.
pub fn left(app: &AppHandle) {
    let popup = app.state::<Popup>();
    let mut state = popup.0.lock().expect("popup lock");
    if std::mem::take(&mut state.is_open) {
        state.left = Some(Instant::now());
        let _ = window(app).hide();
    }
}

fn pop_up(app: &AppHandle, icon: Rect) {
    let popup = app.state::<Popup>();
    // This click is what has just hidden it.
    if popup.0.lock().expect("popup lock").left.take().is_some_and(|left| left.elapsed() < Duration::from_millis(300)) {
        return;
    }
    let window = window(app);
    if let Ok(Some(place)) = place(&window, icon) {
        let _ = window.set_position(place);
    }
    show(app);
    popup.0.lock().expect("popup lock").is_open = true;
}

/// Above the icon or below it, where there is room, and never past the edge of the screen.
fn place(window: &WebviewWindow, icon: Rect) -> Result<Option<PhysicalPosition<i32>>> {
    let at = icon.position.to_physical::<f64>(1.0);
    let Some(screen) = window.monitor_from_point(at.x, at.y)? else { return Ok(None) };
    let (icon_size, size) = (icon.size.to_physical::<f64>(1.0), window.outer_size()?.cast::<f64>());
    let (corner, whole) = (screen.position().cast::<f64>(), screen.size().cast::<f64>());
    let x = (at.x + icon_size.width / 2.0 - size.width / 2.0).min(corner.x + whole.width - size.width).max(corner.x);
    let is_at_the_top = at.y < corner.y + whole.height / 2.0;
    let y = if is_at_the_top { at.y + icon_size.height } else { at.y - size.height };
    Ok(Some(PhysicalPosition::new(x, y).cast()))
}
