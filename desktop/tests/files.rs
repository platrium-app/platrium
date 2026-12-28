//! Tests of working with files with `platrium` against a real engine. They are `#[ignore]`d because they need
//! one. `npx nx e2e desktop` starts a throwaway engine for them, with `sdk/e2e/run.sh`.

#![cfg(unix)]

mod common;

use std::fs;
use std::os::unix::fs::PermissionsExt;

use reqwest::Client;
use serde_json::{Value, json};

use common::{Cli, graphql, server, some_bytes, var};

const CHUNK: usize = 4 * 1024 * 1024;

/// Makes a token as the web app does, with the password of the test account.
async fn new_token() -> String {
    let http = Client::new();
    let login = json!({ "idp_id": var("PLATRIUM_E2E_IDP"), "email": "testing@platrium.org", "password": "12345678" });
    let signed_in = http.post(format!("{}/api/auth/login", server())).json(&login).send().await.unwrap();
    let cookie = signed_in.headers()["set-cookie"].to_str().unwrap().split(';').next().unwrap().to_string();
    let made = http.post(format!("{}/api/auth/clients", server())).header("cookie", cookie).json(&json!({ "name": "desktop" }));
    let made: Value = made.send().await.unwrap().json().await.unwrap();
    made["token"].as_str().unwrap().to_string()
}

#[tokio::test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
async fn signing_in_and_out() {
    let mut cli = Cli::new();
    cli.signed_in = false;
    assert_eq!(cli.fail(&["ls"]).0, 3);

    let refused = cli.run_with(&["login", &server(), "--token"], "plt_wrong\n");
    assert_eq!(refused.status.code(), Some(3), "{refused:?}");
    assert!(!cli.home.path().join("config").exists(), "a token that doesn't work is not saved");

    let token = new_token().await;
    let output = cli.run_with(&["login", &format!("{}/folder/x", server()), "--token"], &format!("{token}\n"));
    assert!(output.status.success() && output.stdout.is_empty(), "{output:?}");
    assert!(cli.run(&["ls"]).contains("My Drive/"));

    cli.run(&["logout"]);
    assert_eq!(cli.fail(&["ls"]).0, 3);
    let answer = graphql(Some(&token), "{ me { id } }", json!({})).await;
    assert_eq!(answer["message"], "Invalid or expired token", "the token is gone from the server too");
    cli.run(&["logout"]);
}

#[test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
fn a_folder_goes_there_and_back() {
    let cli = Cli::new();
    let there = cli.folder("back and forth");
    let big = some_bytes(2 * CHUNK + 5);
    cli.write("photos/a.txt", "a");
    cli.write("photos/empty.txt", "");
    cli.write("photos/Trip/big.bin", &big);
    cli.write("photos/Trip/Cafe\u{301}.txt", "accents");
    fs::create_dir(cli.home.path().join("photos/nothing")).unwrap();

    cli.run(&["cp", "photos", &there]);
    assert_eq!(cli.names(&there), ["photos"]);
    assert_eq!(cli.names(&format!("{there}/photos/")), ["Trip", "a.txt", "empty.txt", "nothing"]);
    // `ls` works without the colon too, and shows a file as itself.
    assert_eq!(cli.list(&format!("{there}/photos/Trip/big.bin")[1..])[0]["size"], big.len());

    cli.run(&["cp", &format!("{there}/photos"), "copy"]);
    assert!(cli.read("copy/Trip/big.bin") == big);
    assert_eq!(cli.read("copy/a.txt"), b"a");
    assert_eq!(cli.read("copy/empty.txt"), b"");
    assert_eq!(cli.read("copy/Trip/Café.txt"), b"accents");
    assert!(cli.home.path().join("copy/nothing").is_dir());

    // A file, under its own name and under a new one.
    cli.run(&["cp", &format!("{there}/photos/a.txt"), "."]);
    cli.run(&["cp", &format!("{there}/photos/a.txt"), "b.txt"]);
    assert_eq!((cli.read("a.txt"), cli.read("b.txt")), (b"a".to_vec(), b"a".to_vec()));
}

#[tokio::test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
async fn copying_again_adds_versions_and_no_twins() {
    let cli = Cli::new();
    let there = cli.folder("again");
    cli.write("docs/plan.txt", "first");
    cli.write("docs/old/note.txt", "note");
    cli.run(&["cp", "docs", &there]);

    cli.write("docs/plan.txt", "second");
    cli.write("docs/old/new.txt", "new");
    cli.write("docs/more/x.txt", "x");
    cli.run(&["cp", "docs", &there]);
    cli.run(&["cp", "docs/plan.txt", &format!("{there}/docs/old/note.txt")]);
    assert_eq!(cli.names(&there), ["docs"]);
    assert_eq!(cli.names(&format!("{there}/docs")), ["more", "old", "plan.txt"]);
    assert_eq!(cli.names(&format!("{there}/docs/old")), ["new.txt", "note.txt"]);

    let plan = cli.list(&format!("{there}/docs/plan.txt")).remove(0);
    let query = "query($id: ID!) { item(id: $id) { ... on File { versions { size } } } }";
    let answer = graphql(Some(&var("PLATRIUM_E2E_TOKEN")), query, json!({ "id": plan["id"] })).await;
    assert_eq!(answer["data"]["item"]["versions"], json!([{ "size": 6 }, { "size": 5 }]), "{answer}");

    // A folder doesn't become a file, or the other way round.
    assert_eq!(cli.fail(&["cp", "docs", &format!("{there}/docs/plan.txt")]).0, 1);
    cli.write("other/docs/old", "a file");
    assert_eq!(cli.fail(&["cp", "other/docs", &there]).0, 1);
}

#[test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
fn nothing_here_is_replaced() {
    let cli = Cli::new();
    let there = cli.folder("careful");
    cli.write("a.txt", "theirs");
    cli.run(&["cp", "a.txt", &there]);
    cli.write("a.txt", "mine");
    for to in [".", "a.txt"] {
        let (code, message) = cli.fail(&["cp", &format!("{there}/a.txt"), to]);
        assert!(code == 1 && message.contains("exists already"), "{message}");
    }
    assert_eq!(cli.read("a.txt"), b"mine");
    assert_eq!(fs::read_dir(cli.home.path()).unwrap().count(), 2, "nothing half written is left");
}

#[test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
fn one_bad_file_does_not_stop_the_others() {
    let cli = Cli::new();
    let there = cli.folder("partly");
    cli.write("docs/closed/secret.txt", "secret");
    cli.write("docs/open.txt", "open");
    let secret = cli.home.path().join("docs/closed/secret.txt");
    fs::set_permissions(&secret, fs::Permissions::from_mode(0o000)).unwrap();
    let (code, message) = cli.fail(&["cp", "docs", &there]);
    assert_eq!(code, 1);
    assert!(message.contains("docs/closed/secret.txt: Permission denied") && message.contains("1 file copied, 1 not"), "{message}");
    assert_eq!(cli.names(&format!("{there}/docs")), ["closed", "open.txt"]);
}

#[tokio::test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
async fn names_that_are_not_clear_are_refused() {
    let cli = Cli::new();
    let there = cli.folder("twins");
    let id = cli.list(":My Drive").into_iter().find(|i| i["name"] == "twins").unwrap()["id"].clone();
    for _ in 0..2 {
        let query = "mutation($id: ID!) { createFolder(parentId: $id, name: \"twin\") { id } }";
        graphql(Some(&var("PLATRIUM_E2E_TOKEN")), query, json!({ "id": id })).await;
    }
    assert_eq!(cli.names(&there), ["twin", "twin"]);
    cli.write("a.txt", "a");
    let twin = format!("{there}/twin");
    for args in [vec!["ls", &twin], vec!["cp", &twin, "here"], vec!["cp", "a.txt", &twin], vec!["share", &twin]] {
        let (code, message) = cli.fail(&args);
        assert!(code == 1 && message.contains("several items are named \"twin\""), "{args:?}: {message}");
    }
}

#[tokio::test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
async fn a_shared_link_opens_for_anyone_only_when_public() {
    let cli = Cli::new();
    let there = cli.folder("shared");
    cli.write("a.txt", "a");
    cli.run(&["cp", "a.txt", &there]);
    let file = format!("{there}/a.txt");
    let id = cli.list(&file)[0]["id"].clone();
    let link = format!("{}/file/{}\n", server(), id.as_str().unwrap());
    let anyone = || graphql(None, "query($id: ID!) { item(id: $id) { name myCapabilities } }", json!({ "id": id }));

    assert_eq!(cli.run(&["share", &file]), link);
    assert!(anyone().await["data"]["item"].is_null(), "printing the link shares nothing");
    for _ in 0..2 {
        assert_eq!(cli.run(&["share", "--public", &file]), link);
    }
    let seen = anyone().await["data"]["item"].clone();
    assert_eq!(seen["name"], "a.txt");
    assert!(!seen["myCapabilities"].as_array().unwrap().contains(&json!("EDIT")), "{seen}");
    assert!(cli.run(&["share", &there]).contains("/folder/"));
}

#[test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
fn scripts_can_tell_errors_apart() {
    let cli = Cli::new();
    cli.write("a.txt", "a");
    for (args, code) in [
        (vec!["cp", "a.txt", "b.txt"], 2),
        (vec!["cp", ":My Drive/a", ":My Drive/b"], 2),
        (vec!["cp", "a.txt"], 2),
        (vec!["cp", "a.txt", ":"], 2),
        (vec!["login", "ftp://x"], 2),
        (vec!["ls", "No Drive"], 4),
        (vec!["ls", "My Drive/nothing"], 4),
        (vec!["cp", ":My Drive/nothing", "."], 4),
        (vec!["cp", "a.txt", ":My Drive/nothing/"], 4),
        (vec!["cp", "a.txt", ":My Drive/nothing/a.txt"], 4),
        (vec!["cp", "nowhere", ":My Drive"], 1),
    ] {
        let (got, message) = cli.fail(&args);
        assert_eq!(got, code, "{args:?}: {message}");
    }
}
