//! What people and scripts get to see.

use std::io::{ErrorKind, IsTerminal, Write, stderr, stdout};
use std::pin::pin;
use std::time::{Duration, Instant};

use super::error::{Error, Result};

/// Prints a result. Whoever reads it may stop early, as `head` does.
pub fn print(text: &str) -> Result<()> {
    match stdout().write_all(text.as_bytes()).and_then(|()| stdout().flush()) {
        Err(e) if e.kind() != ErrorKind::BrokenPipe => Err(Error::new(e)),
        _ => Ok(()),
    }
}

/// Tells something on the side, away from the result.
pub fn note(text: &str) {
    eprintln!("platrium: {}", printable(text));
}

/// Tells something that only a person who is watching wants to know.
pub fn tell(text: &str) {
    if stderr().is_terminal() {
        eprintln!("{}", printable(text));
    }
}

/// Names come from other people, and must not be able to control the terminal.
pub fn printable(text: &str) -> String {
    text.chars().map(|c| if c.is_control() { '?' } else { c }).collect()
}

pub fn size(bytes: u64) -> String {
    let (mut n, mut unit) = (bytes as f64, "B");
    for next in ["kB", "MB", "GB", "TB"] {
        if n < 999.95 {
            break;
        }
        (n, unit) = (n / 1000.0, next);
    }
    if unit == "B" { format!("{bytes} B") } else { format!("{n:.1} {unit}") }
}

pub fn files(n: usize) -> String {
    if n == 1 { "1 file".into() } else { format!("{n} files") }
}

/// Does some work, and keeps a line about it on the screen while a person is watching.
pub async fn watched<T>(work: impl Future<Output = T>, progress: impl Fn() -> String) -> T {
    if !stderr().is_terminal() {
        return work.await;
    }
    let started = Instant::now();
    let mut tick = tokio::time::interval(Duration::from_millis(200));
    let mut work = pin!(work);
    let _line = Line;
    loop {
        tokio::select! {
            done = &mut work => return done,
            _ = tick.tick() => {
                let seconds = started.elapsed().as_secs();
                eprint!("{CLEAR}{}  {}:{:02}", progress(), seconds / 60, seconds % 60);
            }
        }
    }
}

const CLEAR: &str = "\r\x1b[K";

/// The line of progress. It goes when the work is done or was interrupted.
struct Line;

impl Drop for Line {
    fn drop(&mut self) {
        eprint!("{CLEAR}");
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn sizes_are_short() {
        for (bytes, text) in [(0, "0 B"), (999, "999 B"), (1000, "1.0 kB"), (999_949, "999.9 kB"), (999_950, "1.0 MB"), (4_200_000_000, "4.2 GB")] {
            assert_eq!(size(bytes), text);
        }
    }

    #[test]
    fn names_cannot_control_the_terminal() {
        assert_eq!(printable("a\x1b[2Jb\nc\u{9b}é"), "a?[2Jb?c?é");
    }
}
