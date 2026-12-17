//! A streaming zip writer for downloading folders as one archive.
//!
//! Files are stored, not compressed: the chunks are already what travels, and a
//! viewer rarely wants a half-second of CPU per megabyte to unpack a photo. Each
//! file is followed by a data descriptor holding its CRC-32, so the archive can
//! be written strictly front to back as chunks arrive, which is all a browser's
//! `WritableStream` allows. Sizes are known from the download ticket, so a file
//! that needs zip64 (4 GiB and over) says so in its header, and the archive
//! switches to zip64 records at the end when it must.
//!
//! The writer does no I/O. Every method that has bytes to write returns them,
//! and the caller writes them in order, so the same code serves a browser stream
//! and a file descriptor, and tests can read the result back with an
//! independent zip reader.

use crc32fast::Hasher;

const LOCAL_SIG: u32 = 0x0403_4b50;
const CENTRAL_SIG: u32 = 0x0201_4b50;
const EOCD_SIG: u32 = 0x0605_4b50;
const EOCD64_SIG: u32 = 0x0606_4b50;
const EOCD64_LOCATOR_SIG: u32 = 0x0706_4b50;
const DESCRIPTOR_SIG: u32 = 0x0807_4b50;

/// "Version needed to extract": 2.0 for plain entries, 4.5 for zip64 ones.
const VERSION_PLAIN: u16 = 20;
const VERSION_ZIP64: u16 = 45;
/// "Version made by": Unix (3), spec version 6.3.
const MADE_BY_UNIX: u16 = (3 << 8) | 63;

/// Bit 3: sizes and CRC follow the data. Bit 11: names are UTF-8.
const FLAGS: u16 = (1 << 3) | (1 << 11);

const U32_MAX: u64 = 0xFFFF_FFFF;
const U16_MAX: u64 = 0xFFFF;

/// The DOS date and time of 1980-01-01 00:00, the zip epoch, used when the
/// caller has no better one.
pub const DOS_EPOCH: (u16, u16) = (0x0021, 0);

/// Converts a Unix time to the DOS `(date, time)` pair a zip stores.
pub fn dos_from_unix(secs: i64) -> (u16, u16) {
    let days = secs.div_euclid(86_400);
    let rem = secs.rem_euclid(86_400);
    // Civil date from days since 1970-01-01 (Howard Hinnant's algorithm).
    let z = days + 719_468;
    let era = z.div_euclid(146_097);
    let doe = z.rem_euclid(146_097);
    let yoe = (doe - doe / 1460 + doe / 36_524 - doe / 146_096) / 365;
    let y = yoe + era * 400;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let d = doy - (153 * mp + 2) / 5 + 1;
    let m = if mp < 10 { mp + 3 } else { mp - 9 };
    let year = if m <= 2 { y + 1 } else { y };
    if year < 1980 {
        return DOS_EPOCH;
    }
    let year = (year - 1980).min(127) as u16;
    let date = (year << 9) | ((m as u16) << 5) | d as u16;
    let time = (((rem / 3600) as u16) << 11) | ((((rem % 3600) / 60) as u16) << 5) | (((rem % 60) / 2) as u16);
    (date, time)
}

#[derive(Debug, PartialEq, Eq)]
pub enum ZipError {
    /// A file was ended before, or after, the size it was begun with.
    SizeMismatch { path: String, expected: u64, actual: u64 },
    /// `end_file` or `write_data` with no file begun, or `begin_file` inside one.
    Sequence(&'static str),
}

impl std::fmt::Display for ZipError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            ZipError::SizeMismatch { path, expected, actual } => {
                write!(f, "{path}: expected {expected} bytes but wrote {actual}")
            }
            ZipError::Sequence(what) => write!(f, "zip writer misuse: {what}"),
        }
    }
}

impl std::error::Error for ZipError {}

struct Entry {
    name: Vec<u8>,
    is_dir: bool,
    crc: u32,
    size: u64,
    offset: u64,
    zip64: bool,
}

struct Open {
    entry: usize,
    hasher: Hasher,
    written: u64,
}

pub struct ZipWriter {
    dos: (u16, u16),
    /// A file at or over this size is written as zip64. 4 GiB in production;
    /// tests lower it to exercise the zip64 path without writing gigabytes.
    zip64_threshold: u64,
    /// More entries than this makes the end records zip64. 65535 in production.
    zip64_entry_limit: u64,
    offset: u64,
    entries: Vec<Entry>,
    open: Option<Open>,
}

impl ZipWriter {
    pub fn new(dos: (u16, u16)) -> Self {
        Self {
            dos,
            zip64_threshold: U32_MAX,
            zip64_entry_limit: U16_MAX,
            offset: 0,
            entries: Vec::new(),
            open: None,
        }
    }

    #[cfg(test)]
    pub fn with_limits(dos: (u16, u16), zip64_threshold: u64, zip64_entry_limit: u64) -> Self {
        Self { zip64_threshold, zip64_entry_limit, ..Self::new(dos) }
    }

    /// How many bytes have been produced so far.
    #[allow(dead_code)]
    pub fn offset(&self) -> u64 {
        self.offset
    }

    /// Cleans an archive path: forward slashes, no leading slash, no `.` or `..`.
    fn clean(path: &str) -> Vec<u8> {
        path.replace('\\', "/")
            .split('/')
            .filter(|s| !s.is_empty() && *s != "." && *s != "..")
            .collect::<Vec<_>>()
            .join("/")
            .into_bytes()
    }

    /// An entry for a folder, so empty ones survive.
    pub fn add_directory(&mut self, path: &str) -> Result<Vec<u8>, ZipError> {
        if self.open.is_some() {
            return Err(ZipError::Sequence("add_directory inside a file"));
        }
        let mut name = Self::clean(path);
        if name.is_empty() {
            return Ok(Vec::new());
        }
        name.push(b'/');
        let offset = self.offset;
        let mut out = Vec::with_capacity(30 + name.len());
        self.local_header(&mut out, &name, false, true);
        // A folder has no data, so its sizes are known and need no descriptor.
        self.entries.push(Entry { name, is_dir: true, crc: 0, size: 0, offset, zip64: false });
        self.offset += out.len() as u64;
        Ok(out)
    }

    /// Starts a file of `size` bytes and returns its local header. The caller
    /// then writes the data itself, reporting each piece through `write_data`.
    pub fn begin_file(&mut self, path: &str, size: u64) -> Result<Vec<u8>, ZipError> {
        if self.open.is_some() {
            return Err(ZipError::Sequence("begin_file inside a file"));
        }
        let name = Self::clean(path);
        let zip64 = size >= self.zip64_threshold;
        let offset = self.offset;
        let mut out = Vec::with_capacity(30 + name.len() + 20);
        self.local_header(&mut out, &name, zip64, false);
        self.entries.push(Entry { name, is_dir: false, crc: 0, size, offset, zip64 });
        self.offset += out.len() as u64;
        self.open = Some(Open { entry: self.entries.len() - 1, hasher: Hasher::new(), written: 0 });
        Ok(out)
    }

    /// Records a piece of the current file's data. The caller writes the bytes
    /// to the output itself, between the header and the descriptor.
    pub fn write_data(&mut self, data: &[u8]) -> Result<(), ZipError> {
        let open = self.open.as_mut().ok_or(ZipError::Sequence("write_data with no file begun"))?;
        open.hasher.update(data);
        open.written += data.len() as u64;
        self.offset += data.len() as u64;
        Ok(())
    }

    /// Finishes the current file and returns its data descriptor.
    pub fn end_file(&mut self) -> Result<Vec<u8>, ZipError> {
        let open = self.open.take().ok_or(ZipError::Sequence("end_file with no file begun"))?;
        let entry = &mut self.entries[open.entry];
        if open.written != entry.size {
            return Err(ZipError::SizeMismatch {
                path: String::from_utf8_lossy(&entry.name).into_owned(),
                expected: entry.size,
                actual: open.written,
            });
        }
        entry.crc = open.hasher.finalize();

        let mut out = Vec::with_capacity(24);
        put32(&mut out, DESCRIPTOR_SIG);
        put32(&mut out, entry.crc);
        if entry.zip64 {
            put64(&mut out, entry.size);
            put64(&mut out, entry.size);
        } else {
            put32(&mut out, entry.size as u32);
            put32(&mut out, entry.size as u32);
        }
        self.offset += out.len() as u64;
        Ok(out)
    }

    /// The central directory and end records. Call once, after the last file.
    pub fn finish(&mut self) -> Result<Vec<u8>, ZipError> {
        if self.open.is_some() {
            return Err(ZipError::Sequence("finish inside a file"));
        }
        let mut out = Vec::new();
        let cd_start = self.offset;
        for e in &self.entries {
            let big_offset = e.offset >= U32_MAX;
            let big_size = e.zip64;
            let mut extra = Vec::new();
            if big_size || big_offset {
                // zip64 extra: only the fields whose 32-bit value is 0xFFFFFFFF, in this order.
                let mut data = Vec::new();
                if big_size {
                    put64(&mut data, e.size);
                    put64(&mut data, e.size);
                }
                if big_offset {
                    put64(&mut data, e.offset);
                }
                put16(&mut extra, 0x0001);
                put16(&mut extra, data.len() as u16);
                extra.extend_from_slice(&data);
            }
            let needs64 = big_size || big_offset;
            put32(&mut out, CENTRAL_SIG);
            put16(&mut out, MADE_BY_UNIX);
            put16(&mut out, if needs64 { VERSION_ZIP64 } else { VERSION_PLAIN });
            put16(&mut out, if e.is_dir { 1 << 11 } else { FLAGS });
            put16(&mut out, 0); // stored
            put16(&mut out, self.dos.1);
            put16(&mut out, self.dos.0);
            put32(&mut out, e.crc);
            put32(&mut out, if big_size { U32_MAX as u32 } else { e.size as u32 });
            put32(&mut out, if big_size { U32_MAX as u32 } else { e.size as u32 });
            put16(&mut out, e.name.len() as u16);
            put16(&mut out, extra.len() as u16);
            put16(&mut out, 0); // comment
            put16(&mut out, 0); // disk number
            put16(&mut out, 0); // internal attributes
            // External attributes: the Unix mode in the high half, and the DOS directory bit for folders.
            put32(&mut out, if e.is_dir { (0o040_755u32 << 16) | 0x10 } else { 0o100_644u32 << 16 });
            put32(&mut out, if big_offset { U32_MAX as u32 } else { e.offset as u32 });
            out.extend_from_slice(&e.name);
            out.extend_from_slice(&extra);
        }
        let cd_size = out.len() as u64;
        let count = self.entries.len() as u64;

        let zip64_end = count >= self.zip64_entry_limit || cd_start >= U32_MAX || cd_size >= U32_MAX;
        if zip64_end {
            let eocd64_offset = cd_start + cd_size;
            put32(&mut out, EOCD64_SIG);
            put64(&mut out, 44); // size of the rest of this record
            put16(&mut out, MADE_BY_UNIX);
            put16(&mut out, VERSION_ZIP64);
            put32(&mut out, 0); // this disk
            put32(&mut out, 0); // disk with the central directory
            put64(&mut out, count);
            put64(&mut out, count);
            put64(&mut out, cd_size);
            put64(&mut out, cd_start);
            put32(&mut out, EOCD64_LOCATOR_SIG);
            put32(&mut out, 0);
            put64(&mut out, eocd64_offset);
            put32(&mut out, 1); // total disks
        }
        put32(&mut out, EOCD_SIG);
        put16(&mut out, 0);
        put16(&mut out, 0);
        let cap16 = |v: u64| if zip64_end { U16_MAX as u16 } else { v as u16 };
        let cap32 = |v: u64| if zip64_end { U32_MAX as u32 } else { v as u32 };
        put16(&mut out, cap16(count));
        put16(&mut out, cap16(count));
        put32(&mut out, cap32(cd_size));
        put32(&mut out, cap32(cd_start));
        put16(&mut out, 0); // comment length

        self.offset += out.len() as u64;
        Ok(out)
    }

    fn local_header(&self, out: &mut Vec<u8>, name: &[u8], zip64: bool, is_dir: bool) {
        let extra_len: u16 = if zip64 { 4 + 16 } else { 0 };
        put32(out, LOCAL_SIG);
        put16(out, if zip64 { VERSION_ZIP64 } else { VERSION_PLAIN });
        // A folder has nothing to describe afterwards: its sizes and CRC are zero for good.
        put16(out, if is_dir { 1 << 11 } else { FLAGS });
        put16(out, 0); // stored
        put16(out, self.dos.1);
        put16(out, self.dos.0);
        put32(out, 0); // CRC: in the descriptor
        put32(out, if zip64 { U32_MAX as u32 } else { 0 });
        put32(out, if zip64 { U32_MAX as u32 } else { 0 });
        put16(out, name.len() as u16);
        put16(out, extra_len);
        out.extend_from_slice(name);
        if zip64 {
            // Real sizes are not known to the descriptor-based reader yet; zeros, as `zipfile` does.
            put16(out, 0x0001);
            put16(out, 16);
            put64(out, 0);
            put64(out, 0);
        }
    }
}

fn put16(out: &mut Vec<u8>, v: u16) {
    out.extend_from_slice(&v.to_le_bytes());
}
fn put32(out: &mut Vec<u8>, v: u32) {
    out.extend_from_slice(&v.to_le_bytes());
}
fn put64(out: &mut Vec<u8>, v: u64) {
    out.extend_from_slice(&v.to_le_bytes());
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::{Cursor, Read};

    /// Writes files the way a download does: header, data in pieces, descriptor.
    fn build(mut w: ZipWriter, files: &[(&str, &[u8])], dirs: &[&str]) -> Vec<u8> {
        let mut out = Vec::new();
        for d in dirs {
            out.extend(w.add_directory(d).unwrap());
        }
        for (path, data) in files {
            out.extend(w.begin_file(path, data.len() as u64).unwrap());
            for piece in data.chunks(7) {
                w.write_data(piece).unwrap();
                out.extend_from_slice(piece);
            }
            out.extend(w.end_file().unwrap());
        }
        out.extend(w.finish().unwrap());
        assert_eq!(out.len() as u64, w.offset(), "offset must track the bytes produced");
        out
    }

    fn read_all(bytes: Vec<u8>) -> Vec<(String, Vec<u8>)> {
        let mut ar = zip::ZipArchive::new(Cursor::new(bytes)).expect("an independent reader must open the archive");
        (0..ar.len())
            .map(|i| {
                let mut f = ar.by_index(i).unwrap();
                let mut data = Vec::new();
                f.read_to_end(&mut data).unwrap();
                (f.name().to_string(), data)
            })
            .collect()
    }

    #[test]
    fn an_independent_reader_reads_files_back_with_valid_crcs() {
        let files: &[(&str, &[u8])] = &[
            ("a.txt", b"hello zip"),
            ("dir/sub/b.bin", &[0u8, 255, 1, 254, 2, 253]),
            ("empty.txt", b""),
            ("日本語/ファイル.txt", "こんにちは".as_bytes()),
        ];
        let out = read_all(build(ZipWriter::new(DOS_EPOCH), files, &["dir", "dir/sub", "日本語", "emptydir"]));
        let names: Vec<_> = out.iter().map(|(n, _)| n.as_str()).collect();
        assert_eq!(names, ["dir/", "dir/sub/", "日本語/", "emptydir/", "a.txt", "dir/sub/b.bin", "empty.txt", "日本語/ファイル.txt"]);
        for (path, data) in files {
            let got = &out.iter().find(|(n, _)| n == path).unwrap().1;
            assert_eq!(got, data, "{path}");
        }
        // Folders have no content.
        assert!(out.iter().filter(|(n, _)| n.ends_with('/')).all(|(_, d)| d.is_empty()));
    }

    #[test]
    fn zip64_entries_and_end_records_are_readable() {
        // Force the zip64 paths: every file counts as huge, and more than 3 entries means zip64 end records.
        let w = ZipWriter::with_limits(DOS_EPOCH, 1, 3);
        let files: &[(&str, &[u8])] = &[("one", b"first file"), ("two/x", b"second"), ("three", b"third!"), ("four", b"4")];
        let out = read_all(build(w, files, &["two"]));
        for (path, data) in files {
            assert_eq!(&out.iter().find(|(n, _)| n == path).unwrap().1, data, "{path}");
        }
    }

    #[test]
    fn many_entries_use_zip64_end_records_at_the_real_limit() {
        let mut w = ZipWriter::new(DOS_EPOCH);
        let mut out = Vec::new();
        for i in 0..70_000u32 {
            out.extend(w.begin_file(&format!("f/{i}"), 0).unwrap());
            out.extend(w.end_file().unwrap());
        }
        out.extend(w.finish().unwrap());
        let ar = zip::ZipArchive::new(Cursor::new(out)).unwrap();
        assert_eq!(ar.len(), 70_000);
    }

    #[test]
    fn paths_are_cleaned() {
        let out = read_all(build(ZipWriter::new(DOS_EPOCH), &[("/abs/../x\\y.txt", b"1"), ("./a/./b.txt", b"2")], &[]));
        let names: Vec<_> = out.iter().map(|(n, _)| n.as_str()).collect();
        assert_eq!(names, ["abs/x/y.txt", "a/b.txt"]);
    }

    #[test]
    fn a_file_that_changes_size_is_an_error_not_a_corrupt_archive() {
        let mut w = ZipWriter::new(DOS_EPOCH);
        w.begin_file("f", 10).unwrap();
        w.write_data(b"short").unwrap();
        assert!(matches!(w.end_file(), Err(ZipError::SizeMismatch { expected: 10, actual: 5, .. })));
    }

    #[test]
    fn misuse_is_reported() {
        let mut w = ZipWriter::new(DOS_EPOCH);
        assert!(matches!(w.write_data(b"x"), Err(ZipError::Sequence(_))));
        assert!(matches!(w.end_file(), Err(ZipError::Sequence(_))));
        w.begin_file("f", 0).unwrap();
        assert!(matches!(w.begin_file("g", 0), Err(ZipError::Sequence(_))));
        assert!(matches!(w.add_directory("d"), Err(ZipError::Sequence(_))));
        assert!(matches!(w.finish(), Err(ZipError::Sequence(_))));
    }

    #[test]
    fn dos_times_round_trip() {
        // 2026-10-11 17:49:34 UTC
        let (date, time) = dos_from_unix(1_791_740_974);
        assert_eq!(((date >> 9) + 1980, (date >> 5) & 0xF, date & 0x1F), (2026, 10, 11));
        assert_eq!((time >> 11, (time >> 5) & 0x3F, (time & 0x1F) * 2), (17, 49, 34));
        assert_eq!(dos_from_unix(0), DOS_EPOCH, "before 1980 clamps to the zip epoch");
    }
}
