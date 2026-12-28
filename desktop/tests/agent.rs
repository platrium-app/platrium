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
const SOON: Duration = Duration::from_secs(60);

/// The agent, with one account that the command line app signed in.
struct Agent {
    cli: Cli,
    child: Child,
}

impl Agent {
    fn start() -> Self {
        Self::start_at(&server())
    }

    fn start_at(server: &str) -> Self {
        let mut cli = Cli::new();
        cli.signed_in = false;
        let output = cli.run_with(&["login", server, "--token"], &format!("{}\n", var("PLATRIUM_E2E_TOKEN")));
        assert!(output.status.success(), "{output:?}");
        let child = Self::spawn(&cli);
        let agent = Self { cli, child };
        agent.wait_until("it is mounted", || fs::read_dir(agent.drive()).is_ok());
        agent
    }

    fn command(cli: &Cli) -> Command {
        let mut command = Command::new(env!("CARGO_BIN_EXE_platrium-agent"));
        for (name, folder) in [("XDG_CONFIG_HOME", "config"), ("XDG_STATE_HOME", "state"), ("XDG_CACHE_HOME", "cache"), ("XDG_DATA_HOME", "data")] {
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

    /// Runs a shell command in a folder.
    fn sh(&self, folder: &Path, command: &str) {
        let output = Command::new("sh").args(["-ec", command]).current_dir(folder).env("HOME", self.cli.home.path()).output().unwrap();
        assert!(output.status.success(), "{command}: {output:?}");
    }

    /// What the server doesn't have yet.
    fn unsent(&self) -> String {
        let output = Self::command(&self.cli).arg("--unsent").output().unwrap();
        assert!(output.status.success(), "{output:?}");
        String::from_utf8(output.stdout).unwrap()
    }

    fn wait_until_sent(&self) {
        self.wait_until("everything is sent", || self.unsent().is_empty());
    }

    /// Downloads a folder from the server, past the mount.
    fn download(&self, folder: &str) -> PathBuf {
        let to = tempfile::tempdir_in(self.cli.home.path()).unwrap().keep();
        self.cli.run(&["cp", folder, to.to_str().unwrap()]);
        to.join(folder.rsplit('/').next().unwrap())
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
    assert_eq!((about.len(), about.mode() & 0o777, about.uid()), (big.len() as u64, 0o600, fs::metadata(agent.cli.home.path()).unwrap().uid()));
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

    // Drives can't be added or changed here, and what isn't there says so.
    assert!(fs::write(agent.mount().join("new"), "x").is_err());
    assert!(fs::create_dir(agent.drive().with_file_name("new")).is_err());
    assert!(fs::rename(agent.drive(), agent.drive().with_file_name("new")).is_err());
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

#[tokio::test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
async fn programs_can_change_files() {
    let agent = Agent::start();
    let there = agent.cli.folder("agent-writing");
    agent.upload(&there, "a.txt", b"old");
    let folder = agent.drive().join("agent-writing");
    agent.wait_until("the folder is there", || folder.is_dir());
    let id = || agent.cli.list(&there).into_iter().find(|i| i["name"] == "a.txt").unwrap()["id"].clone();
    let before = id();

    let big = some_bytes(9 * 1024 * 1024 + 3);
    fs::write(agent.cli.home.path().join("big"), &big).unwrap();
    agent.sh(&folder, "mkdir -p x/y; cp ../../../../big x/y/big; cmp x/y/big ../../../../big; mv x/y/big x/big2; rmdir x/y");
    agent.sh(&folder, "echo 1 > log; echo 2 >> log; echo 3 >> log; test $(wc -l < log) = 3; truncate -s 2 log; touch -d 2020-01-01 log");
    agent.sh(&folder, "echo gone > gone; rm gone; ! cat gone 2>/dev/null; mkdir deep; touch deep/1 deep/2; rm -r deep");
    // An editor that writes a new file over the old one.
    agent.sh(&folder, "echo new > a.txt.new; mv a.txt.new a.txt; test $(cat a.txt) = new");
    // Changing the middle keeps the rest.
    File::options().write(true).open(folder.join("x/big2")).unwrap().write_at(b"middle", 5_000_000).unwrap();
    let mut changed = big.clone();
    changed[5_000_000..5_000_006].copy_from_slice(b"middle");
    assert!(fs::read(folder.join("x/big2")).unwrap() == changed);

    let modified = || fs::metadata(folder.join("a.txt")).unwrap().modified().unwrap();
    let saved = modified();
    agent.wait_until_sent();
    let copy = agent.download(&there);
    assert_eq!(names(&copy), ["a.txt", "log", "x"]);
    assert_eq!(fs::read(copy.join("a.txt")).unwrap(), b"new\n");
    assert_eq!(fs::read(copy.join("log")).unwrap(), b"1\n");
    assert!(fs::read(copy.join("x/big2")).unwrap() == changed);
    assert_eq!(id(), before, "it is still the same file, with its history and links");
    std::thread::sleep(Duration::from_secs(22)); // The feed tells of all this.
    assert_eq!(modified(), saved, "editors would think that somebody else changed it");
}

#[tokio::test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
async fn git_works_in_it() {
    let agent = Agent::start();
    let there = agent.cli.folder("agent-git");
    let folder = agent.drive().join("agent-git");
    agent.wait_until("the folder is there", || folder.is_dir());
    agent.sh(&folder, "git init -q; git config user.name A; git config user.email a@example.org");
    agent.sh(&folder, "for i in 1 2 3; do echo $i > file$i; git add .; git commit -qm $i; done; git mv file1 moved; git commit -qm 4; git fsck --strict");
    agent.wait_until_sent();
    let copy = agent.download(&there);
    agent.sh(&copy, "git fsck --strict; test $(git log --oneline | wc -l) = 4; test -z \"$(git status --porcelain)\"");
}

#[tokio::test]
#[ignore = "needs a running engine: use npx nx e2e desktop"]
async fn changes_wait_while_the_server_is_away() {
    let line = Line::open().await;
    let mut agent = Agent::start_at(&format!("http://{}", line.address));
    let there = agent.cli.folder("agent-offline");
    agent.upload(&there, "a.txt", b"old");
    agent.upload(&there, "unread.txt", b"unread");
    let folder = agent.drive().join("agent-offline");
    agent.wait_until("the folder is there", || folder.is_dir());
    assert_eq!(fs::read(folder.join("a.txt")).unwrap(), b"old");

    line.cut(true);
    agent.sh(&folder, "echo offline > a.txt; mkdir new; echo b > new/b.txt; mv a.txt new/");
    assert!(fs::read(folder.join("unread.txt")).is_err(), "an error, and not nothing");
    std::thread::sleep(Duration::from_secs(4)); // Sending fails.
    let unsent = agent.unsent();
    for name in ["new", "new/a.txt", "new/b.txt"] {
        assert!(unsent.lines().any(|l| l == format!("testing@platrium.org/My Drive/agent-offline/{name}")), "{unsent}");
    }
    let status = fs::read_to_string(agent.cli.home.path().join("state/platrium/status.json")).unwrap();
    assert!(status.contains(r#""waiting":3"#), "{status}");
    // Not even a crash loses them.
    agent.signal("-KILL");
    agent.child = Agent::spawn(&agent.cli);
    agent.wait_until("it is mounted again", || fs::read(folder.join("new/a.txt")).is_ok_and(|c| c == b"offline\n"));

    line.cut(false);
    agent.wait_until_sent();
    let copy = agent.download(&there);
    assert_eq!((names(&copy), names(&copy.join("new"))), (vec!["new".into(), "unread.txt".into()], vec!["a.txt".into(), "b.txt".into()]));
    assert_eq!(fs::read(copy.join("new/a.txt")).unwrap(), b"offline\n");
    assert_eq!(fs::read(folder.join("unread.txt")).unwrap(), b"unread");

    // What can't be sent any more is kept for the user.
    line.cut(true);
    fs::write(folder.join("last.txt"), "last").unwrap();
    fs::write(agent.cli.home.path().join("config/platrium/accounts.json"), "[]").unwrap();
    let kept = agent.cli.home.path().join("data/platrium/unsent/last.txt");
    agent.wait_until("it is kept", || fs::read(&kept).is_ok_and(|c| c == b"last"));
}

/// A way to the engine that can be cut.
struct Line {
    address: std::net::SocketAddr,
    is_cut: tokio::sync::watch::Sender<bool>,
}

impl Line {
    async fn open() -> Self {
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let address = listener.local_addr().unwrap();
        let is_cut = tokio::sync::watch::Sender::new(false);
        let (cut, to) = (is_cut.clone(), server().split_once("://").unwrap().1.to_string());
        // On a thread of its own, because the tests block theirs.
        let listener = listener.into_std().unwrap();
        std::thread::spawn(move || {
            tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap().block_on(async move {
                let listener = tokio::net::TcpListener::from_std(listener).unwrap();
                loop {
                    let (mut client, _) = listener.accept().await.unwrap();
                    let (mut cut, to) = (cut.subscribe(), to.clone());
                    tokio::spawn(async move {
                        if *cut.borrow_and_update() {
                            return;
                        }
                        let mut engine = tokio::net::TcpStream::connect(to).await.unwrap();
                        tokio::select! {
                            _ = tokio::io::copy_bidirectional(&mut client, &mut engine) => {}
                            _ = cut.changed() => {}
                        }
                    });
                }
            });
        });
        Self { address, is_cut }
    }

    fn cut(&self, cut: bool) {
        self.is_cut.send_replace(cut);
    }
}
