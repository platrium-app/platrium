//! Tests of the `platrium` program against a real engine. They are `#[ignore]`d because they need
//! one. `npx nx e2e desktop` starts a throwaway engine for them, with `sdk/e2e/run.sh`.

use std::io::{BufRead, BufReader, Write};
use std::process::{Command, Output, Stdio};

use platrium_sdk::client::PlatriumClient;
use reqwest::Url;
use serde_json::{Value, json};
use tempfile::TempDir;

const EMAIL: &str = "testing@platrium.org";

fn var(name: &str) -> String {
    std::env::var(name).unwrap_or_else(|_| panic!("{name} is not set: run these with \"npx nx e2e desktop\""))
}

fn server() -> String {
    var("PLATRIUM_E2E_URL").trim_end_matches("/api").to_string()
}

/// The program, on a computer that only this test uses.
struct Computer(TempDir);

impl Computer {
    fn new() -> Self {
        Self(tempfile::tempdir().unwrap())
    }

    fn command(&self, args: &[&str]) -> Command {
        let mut command = Command::new(env!("CARGO_BIN_EXE_platrium"));
        command.args(args).env("XDG_CONFIG_HOME", self.0.path());
        command.stdin(Stdio::piped()).stdout(Stdio::piped()).stderr(Stdio::piped());
        command
    }

    fn run(&self, args: &[&str], input: &str) -> Output {
        let mut child = self.command(args).spawn().unwrap();
        let _ = child.stdin.take().unwrap().write_all(input.as_bytes());
        child.wait_with_output().unwrap()
    }

    fn accounts(&self) -> String {
        String::from_utf8(self.run(&["accounts"], "").stdout).unwrap()
    }

    fn token(&self) -> String {
        let file = std::fs::read(self.0.path().join("platrium/accounts.json")).unwrap();
        serde_json::from_slice::<Value>(&file).unwrap()[0]["token"].as_str().unwrap().into()
    }

    /// Signs in the way a person does, with a browser that has the web app's requests.
    async fn sign_in(&self) {
        let mut child = self.command(&["login", &server(), "--no-browser"]).spawn().unwrap();
        let mut said = BufReader::new(child.stderr.take().unwrap()).lines().map(Result::unwrap);
        let page = Url::parse(&said.find(|line| line.starts_with("http")).unwrap()).unwrap();
        assert_eq!(page.path(), "/authorize");
        let given = |name: &str| page.query_pairs().find(|(n, _)| n == name).unwrap().1.into_owned();

        let browser = reqwest::Client::builder().cookie_store(true).build().unwrap();
        let post = async |path: &str, body: Value| {
            let answer = browser.post(format!("{}{path}", var("PLATRIUM_E2E_URL"))).json(&body).send().await.unwrap();
            answer.error_for_status().unwrap().json::<Value>().await.unwrap()
        };
        post("/auth/login", json!({ "idp_id": var("PLATRIUM_E2E_IDP"), "email": EMAIL, "password": "12345678" })).await;
        let names = ["redirect_uri", "code_challenge", "state", "name", "platform", "app_version"];
        let request = names.into_iter().map(|name| (name.to_string(), given(name).into())).collect();
        let agreed = post("/auth/authorize", Value::Object(request)).await;
        let back = browser.get(agreed["redirect_to"].as_str().unwrap()).send().await.unwrap();
        assert!(back.text().await.unwrap().contains("signed in"));

        let output = child.wait_with_output().unwrap();
        assert!(output.status.success());
        assert_eq!(String::from_utf8(output.stdout).unwrap(), format!("Signed in to {} as {EMAIL}\n", server()));
    }
}

async fn works(token: &str) -> bool {
    PlatriumClient::with_token(&var("PLATRIUM_E2E_URL"), token).unwrap().auth().me().await.is_ok()
}

#[tokio::test]
#[ignore]
async fn sign_in_with_the_browser_and_out() {
    let computer = Computer::new();
    computer.sign_in().await;
    assert_eq!(computer.accounts(), format!("{EMAIL}  {}\n", server()));
    let first = computer.token();
    let clients = PlatriumClient::with_token(&var("PLATRIUM_E2E_URL"), &first).unwrap().auth().list_clients().await.unwrap();
    let this = clients.into_iter().find(|c| c.current).unwrap();
    assert_eq!(this.platform, Some(std::env::consts::OS.to_uppercase()), "it is a device");

    // Again: one account, and the token it had is over.
    computer.sign_in().await;
    assert_eq!(computer.accounts().lines().count(), 1);
    let second = computer.token();
    assert!(!works(&first).await && works(&second).await);

    assert!(computer.run(&["logout"], "").status.success());
    assert_eq!(computer.accounts(), "");
    assert!(!works(&second).await);
}

#[tokio::test]
#[ignore]
async fn sign_in_with_a_token() {
    let computer = Computer::new();
    let refused = computer.run(&["login", &server(), "--token"], "plt_wrong\n");
    assert!(!refused.status.success() && computer.accounts().is_empty());

    // Twice, and the token is still good, because it is the same one.
    for _ in 0..2 {
        assert!(computer.run(&["login", &server(), "--token"], &var("PLATRIUM_E2E_TOKEN")).status.success());
        assert!(works(&computer.token()).await);
    }
    assert_eq!(computer.accounts().lines().count(), 1);
}
