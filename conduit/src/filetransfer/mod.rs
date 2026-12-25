//! Whole files for tools that can't put chunks together, such as curl: `/file/{id}`.

mod headers;
mod routes;

pub use routes::router;
