//! What tests against a real engine share.

#![allow(dead_code)] // No test uses all of it.

use std::fs;
use std::io::Write;
use std::process::{Command, Output, Stdio};

use reqwest::Client;
use serde_json::{Value, json};
use tempfile::TempDir;

pub fn var(name: &str) -> String {
    std::env::var(name).unwrap_or_else(|_| panic!("{name} is not set: run these with \"npx nx e2e desktop\""))
}

pub fn server() -> String {
    var("PLATRIUM_E2E_URL").trim_end_matches("/api").to_string()
}

/// The command, run in a folder that only this test uses.
pub struct Cli {
    pub home: TempDir,
    pub signed_in: bool,
}

impl Cli {
    pub fn new() -> Self {
        Self { home: tempfile::tempdir().unwrap(), signed_in: true }
    }

    pub fn run_with(&self, args: &[&str], input: &str) -> Output {
        let mut command = Command::new(env!("CARGO_BIN_EXE_platrium"));
        command.args(args).current_dir(self.home.path());
        command.env("XDG_CONFIG_HOME", self.home.path().join("config")).env_remove("PLATRIUM_URL").env_remove("PLATRIUM_TOKEN");
        if self.signed_in {
            command.env("PLATRIUM_URL", server()).env("PLATRIUM_TOKEN", var("PLATRIUM_E2E_TOKEN"));
        }
        let mut child = command.stdin(Stdio::piped()).stdout(Stdio::piped()).stderr(Stdio::piped()).spawn().unwrap();
        let _ = child.stdin.take().unwrap().write_all(input.as_bytes());
        child.wait_with_output().unwrap()
    }

    /// Runs a command that works and says nothing on the side.
    pub fn run(&self, args: &[&str]) -> String {
        let output = self.run_with(args, "");
        let errors = String::from_utf8(output.stderr).unwrap();
        assert!(output.status.success() && errors.is_empty(), "{args:?}: {errors}");
        String::from_utf8(output.stdout).unwrap()
    }

    /// Runs a command that fails, and returns its exit code and what it says.
    pub fn fail(&self, args: &[&str]) -> (i32, String) {
        let output = self.run_with(args, "");
        assert!(output.stdout.is_empty(), "errors are not results");
        (output.status.code().unwrap(), String::from_utf8(output.stderr).unwrap())
    }

    pub fn list(&self, path: &str) -> Vec<Value> {
        serde_json::from_str(&self.run(&["ls", "--json", path])).unwrap()
    }

    pub fn names(&self, path: &str) -> Vec<String> {
        self.list(path).iter().map(|i| i["name"].as_str().unwrap().to_string()).collect()
    }

    pub fn write(&self, path: &str, content: impl AsRef<[u8]>) {
        let path = self.home.path().join(path);
        fs::create_dir_all(path.parent().unwrap()).unwrap();
        fs::write(path, content).unwrap();
    }

    pub fn read(&self, path: &str) -> Vec<u8> {
        fs::read(self.home.path().join(path)).unwrap()
    }

    /// Makes an empty folder in the drive, for one test.
    pub fn folder(&self, name: &str) -> String {
        fs::create_dir_all(self.home.path().join("empty")).unwrap();
        let path = format!(":My Drive/{name}");
        self.run(&["cp", "empty", &path]);
        path
    }
}

pub async fn graphql(token: Option<&str>, query: &str, variables: Value) -> Value {
    let request = Client::new().post(format!("{}/graphql", server())).json(&json!({ "query": query, "variables": variables }));
    let request = if let Some(token) = token { request.bearer_auth(token) } else { request };
    request.send().await.unwrap().json().await.unwrap()
}

pub fn some_bytes(len: usize) -> Vec<u8> {
    (0..len as u64).map(|i| (i.wrapping_mul(0x9E37_79B9_7F4A_7C15) >> 56) as u8).collect()
}
