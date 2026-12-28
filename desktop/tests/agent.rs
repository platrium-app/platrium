//! Tests of the folder that `platrium-agent` shows, against a real engine and the real FUSE. They
//! are `#[ignore]`d like those in `files.rs`.

#![cfg(target_os = "linux")]

mod common;

use std::fs::{self, File};
use std::io::{ErrorKind, Read};
use std::os::unix::fs::{FileExt, MetadataExt};
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::time::{Duration, Instant};

use serde_json::json;

use common::{Cli, graphql, server, some_bytes, var};

/// Longer than the agent waits between two looks at the feed.
const SOON: Duration = Duration::from_secs(40);

/// The agent, with one account that the command line app signed in.
struct Agent {
    cli: Cli,
    child: Child,
}

impl Agent {
    fn start() -> Self {
        let mut cli = Cli::new();
        cli.signed_in = false;
        let output = cli.run_with(&["login", &server(), "--token"], &format!("{}\n", var("PLATRIUM_E2E_TOKEN")));
        assert!(output.status.success(), "{output:?}");
        let child = Self::spawn(&cli);
        let agent = Self { cli, child };
        agent.wait_until("it is mounted", || fs::read_dir(agent.drive()).is_ok());
        agent
    }

    fn command(cli: &Cli) -> Command {
        let mut command = Command::new(env!("CARGO_BIN_EXE_platrium-agent"));
        for (name, folder) in [("XDG_CONFIG_HOME", "config"), ("XDG_STATE_HOME", "state"), ("XDG_CACHE_HOME", "cache")] {
            command.env(name, cli.home.path().join(folder));
        }
        command.arg("--mount").arg(cli.home.path().join("mount"));
        command
    }

    fn spawn(cli: &Cli) -> Child {
        Self::command(cli).spawn().unwrap()
    }

    fn mount(&self) -> PathBuf {
        self.cli.home.path().join("mount")
    }

    fn drive(&self) -> PathBuf {
        self.mount().join("testing@platrium.org/My Drive")
    }

    fn wait_until(&self, what: &str, done: impl Fn() -> bool) {
        let began = Instant::now();
        while !done() {
            assert!(began.elapsed() < SOON, "waited too long until {what}");
            std::thread::sleep(Duration::from_millis(20));
        }
    }

    fn signal(&mut self, signal: &str) {
        Command::new("sh").arg("-c").arg(format!("kill {signal} {}", self.child.id())).status().unwrap();
        self.child.wait().unwrap();
    }

    /// Uploads a file, which makes a new version of one that is there.
    fn upload(&self, folder: &str, name: &str, content: &[u8]) {
        self.cli.write(name, content);
        self.cli.run(&["cp", name, &format!("{folder}/")]);
    }
}

impl Drop for Agent {
    fn drop(&mut self) {
        self.signal("-TERM");
        assert!(std::thread::panicking() || names(&self.mount()).is_empty(), "nothing is left mounted");
    }
}

fn names(folder: &Path) -> Vec<String> {
    let mut names: Vec<_> = fs::read_dir(folder).unwrap().map(|e| e.unwrap().file_name().into_string().unwrap()).collect();
    names.sort();
    names
}

#[tokio::test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
async fn files_can_be_read() {
    let agent = Agent::start();
    let there = agent.cli.folder("agent-reading");
    let big = some_bytes(13 * 1024 * 1024 + 7);
    agent.upload(&there, "big.bin", &big);
    agent.upload(&there, "empty.txt", b"");
    agent.upload(&there, "Café.txt", "ü".as_bytes());
    let folder = agent.drive().join("agent-reading");
    agent.wait_until("the folder is there", || folder.is_dir());
    assert_eq!(names(&folder), ["Café.txt", "big.bin", "empty.txt"]);

    let path = folder.join("big.bin");
    let about = fs::metadata(&path).unwrap();
    assert_eq!((about.len(), about.mode() & 0o777, about.uid()), (big.len() as u64, 0o400, fs::metadata(agent.cli.home.path()).unwrap().uid()));
    assert!(about.modified().unwrap().elapsed().unwrap() < Duration::from_secs(300));
    // Out of order, from several threads, and as a whole.
    let file = File::open(&path).unwrap();
    std::thread::scope(|scope| {
        for start in [12_000_000, 4 * 1024 * 1024 - 100, 5, 8_000_000] {
            let (file, big) = (&file, &big);
            scope.spawn(move || {
                let mut part = vec![0; 300_000];
                file.read_exact_at(&mut part, start as u64).unwrap();
                assert!(part == big[start..start + part.len()]);
            });
        }
    });
    assert!(fs::read(&path).unwrap() == big);
    assert!(fs::read(folder.join("empty.txt")).unwrap().is_empty());
    assert_eq!(fs::read_to_string(folder.join("Café.txt")).unwrap(), "ü");

    // Nothing can be changed, and what isn't there says so.
    assert_eq!(fs::write(folder.join("new"), "x").unwrap_err().kind(), ErrorKind::ReadOnlyFilesystem);
    assert_eq!(fs::remove_file(&path).unwrap_err().kind(), ErrorKind::ReadOnlyFilesystem);
    assert_eq!(fs::read(folder.join("no")).unwrap_err().kind(), ErrorKind::NotFound);
    assert_eq!(fs::read_dir(&path).unwrap_err().kind(), ErrorKind::NotADirectory);
}

#[tokio::test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
async fn changes_show_up() {
    let agent = Agent::start();
    let there = agent.cli.folder("agent-changes");
    agent.upload(&there, "a.txt", b"old contents");
    agent.upload(&there, "b.txt", b"b");
    let folder = agent.drive().join("agent-changes");
    agent.wait_until("the folder is there", || folder.is_dir());
    assert_eq!(names(&folder), ["a.txt", "b.txt"]);

    let mut open = File::open(folder.join("a.txt")).unwrap();
    agent.upload(&there, "a.txt", b"new");
    agent.wait_until("the new version is there", || fs::read(folder.join("a.txt")).unwrap() == b"new");
    let mut content = String::new();
    open.read_to_string(&mut content).unwrap();
    assert_eq!(content, "old contents", "who has it open keeps what they opened");
    assert_eq!(open.metadata().unwrap().len(), 12);

    let b = agent.cli.list(&there).into_iter().find(|i| i["name"] == "b.txt").unwrap()["id"].clone();
    let rename = "mutation($id: ID!) { renameItem(id: $id, newName: \"c.txt\") { id } }";
    graphql(Some(&var("PLATRIUM_E2E_TOKEN")), rename, json!({ "id": b })).await;
    agent.wait_until("the new name is there", || names(&folder) == ["a.txt", "c.txt"]);
    let delete = "mutation($id: ID!) { deleteItems(ids: [$id]) { id } }";
    graphql(Some(&var("PLATRIUM_E2E_TOKEN")), delete, json!({ "id": b })).await;
    agent.wait_until("the file is gone", || names(&folder) == ["a.txt"]);
}

#[tokio::test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
async fn it_comes_back_after_a_crash_and_cleans_up_after_signing_out() {
    let mut agent = Agent::start();
    let second = Agent::command(&agent.cli).stderr(Stdio::piped()).output().unwrap();
    assert!(!second.status.success() && String::from_utf8_lossy(&second.stderr).contains("runs already"), "{second:?}");

    agent.signal("-KILL");
    assert!(fs::read_dir(agent.mount()).is_err(), "the crash leaves a dead mount behind");
    agent.child = Agent::spawn(&agent.cli);
    agent.wait_until("it is mounted again", || fs::read_dir(agent.drive()).is_ok());

    let accounts = [agent.cli.home.path().join("state/platrium/accounts"), agent.cli.home.path().join("cache/platrium/accounts")];
    assert!(accounts.iter().all(|folder| names(folder).len() == 1));
    // Not with `logout`, because other tests need the token.
    fs::write(agent.cli.home.path().join("config/platrium/accounts.json"), "[]").unwrap();
    agent.wait_until("the account is gone", || names(&agent.mount()).is_empty());
    agent.wait_until("its files are gone", || accounts.iter().all(|folder| names(folder).is_empty()));
}
