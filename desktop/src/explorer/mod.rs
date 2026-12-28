//! The folder that Explorer shows: files that are only on the server until somebody opens them.

#[cfg(windows)]
mod cloud;
#[cfg(windows)]
mod folder;
pub mod shown;
#[cfg(windows)]
mod watch;

#[cfg(windows)]
pub use folder::{Contents, Explorer, remove};
