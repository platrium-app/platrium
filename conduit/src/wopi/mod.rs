//! WOPI, which lets an editor for documents open and save a file: `/wopi/files/{id}`. What is
//! answered here follows Microsoft's description of a WOPI host:
//! https://learn.microsoft.com/microsoft-365/cloud-storage-partner-program/rest/

mod headers;
mod info;
mod locks;
mod routes;

pub use routes::router;
