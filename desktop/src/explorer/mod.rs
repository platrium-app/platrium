//! The folder that Explorer shows: files that are only on the server until somebody opens them.

#[cfg(windows)]
mod access;
pub mod changes;
#[cfg(windows)]
mod cloud;
#[cfg(test)]
mod fake;
#[cfg(windows)]
mod folder;
pub mod shown;
#[cfg(windows)]
mod watch;

#[cfg(windows)]
pub use cloud::Root;
#[cfg(windows)]
pub use folder::{Contents, Explorer, Looked, remove};
