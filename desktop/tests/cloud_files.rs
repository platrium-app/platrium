//! Checks what Windows itself does with files that are only on the server: they show at once, are
//! fetched when a program opens them, and an edit is noticed. Needs no server and no administrator.
#![cfg(windows)]

use std::ffi::c_void;
use std::fs::File;
use std::os::windows::{ffi::OsStrExt, fs::OpenOptionsExt, io::AsRawHandle, process::CommandExt};
use std::path::Path;
use std::process::Command;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::time::{Duration, Instant};

use windows::Win32::Foundation::{HANDLE, NTSTATUS};
use windows::Win32::Storage::CloudFilters::*;
use windows::Win32::Storage::FileSystem::{
    FILE_ATTRIBUTE_NORMAL, FILE_BASIC_INFO, FILE_READ_ATTRIBUTES,
};
use windows::core::{GUID, HSTRING, PCWSTR, w};

const CONTENT: &[u8] = b"Only on the server until somebody opens it.\r\n";
/// 2026-01-01, as Windows counts.
const TIME: i64 = 134_116_992_000_000_000;

#[derive(Default)]
struct Seen {
    fetched: AtomicUsize,
    closed: AtomicUsize,
}

unsafe extern "system" fn fetch(info: *const CF_CALLBACK_INFO, _: *const CF_CALLBACK_PARAMETERS) {
    let info = unsafe { &*info };
    let seen = unsafe { &*(info.CallbackContext as *const Seen) };
    seen.fetched.fetch_add(1, Ordering::SeqCst);
    if let Some(process) = unsafe { info.ProcessInfo.as_ref() } {
        eprintln!("fetched for {}", unsafe { process.ImagePath.display() });
    }
    let operation = CF_OPERATION_INFO {
        StructSize: size_of::<CF_OPERATION_INFO>() as u32,
        Type: CF_OPERATION_TYPE_TRANSFER_DATA,
        ConnectionKey: info.ConnectionKey,
        TransferKey: info.TransferKey,
        RequestKey: info.RequestKey,
        ..Default::default()
    };
    let mut parameters = CF_OPERATION_PARAMETERS {
        ParamSize: size_of::<CF_OPERATION_PARAMETERS>() as u32,
        Anonymous: CF_OPERATION_PARAMETERS_0 {
            TransferData: CF_OPERATION_PARAMETERS_0_0 {
                CompletionStatus: NTSTATUS(0),
                Buffer: CONTENT.as_ptr() as *const c_void,
                Offset: 0,
                Length: CONTENT.len() as i64,
                ..Default::default()
            },
        },
    };
    if let Err(error) = unsafe { CfExecute(&operation, &mut parameters) } {
        eprintln!("could not hand over the content: {error}");
    }
}

unsafe extern "system" fn closed(info: *const CF_CALLBACK_INFO, _: *const CF_CALLBACK_PARAMETERS) {
    let seen = unsafe { &*((*info).CallbackContext as *const Seen) };
    seen.closed.fetch_add(1, Ordering::SeqCst);
}

/// How many bytes are on this disk, and whether the file is the same as on the server.
fn state(path: &Path) -> (i64, bool) {
    // Opening it to read would fetch it.
    let file = File::options()
        .access_mode(FILE_READ_ATTRIBUTES.0)
        .open(path)
        .unwrap();
    let mut buffer = [0u64; 128];
    unsafe {
        CfGetPlaceholderInfo(
            HANDLE(file.as_raw_handle()),
            CF_PLACEHOLDER_INFO_STANDARD,
            buffer.as_mut_ptr() as *mut c_void,
            size_of_val(&buffer) as u32,
            None,
        )
        .unwrap();
        let info = &*(buffer.as_ptr() as *const CF_PLACEHOLDER_STANDARD_INFO);
        (
            info.OnDiskDataSize,
            info.InSyncState == CF_IN_SYNC_STATE_IN_SYNC,
        )
    }
}

/// Disconnects also if the test fails, so that Windows lets go of the folder.
struct Folder(HSTRING, Option<CF_CONNECTION_KEY>);

impl Drop for Folder {
    fn drop(&mut self) {
        unsafe {
            if let Some(key) = self.1 {
                let _ = CfDisconnectSyncRoot(key);
            }
            let _ = CfUnregisterSyncRoot(&self.0);
        }
    }
}

#[test]
fn a_file_is_fetched_when_it_is_opened_and_an_edit_is_noticed() {
    let seen = Seen::default();
    let place = tempfile::tempdir().unwrap();
    let path = place.path().join("Ideas.txt");
    let mut folder = Folder(HSTRING::from(place.path()), None);

    let registration = CF_SYNC_REGISTRATION {
        StructSize: size_of::<CF_SYNC_REGISTRATION>() as u32,
        ProviderName: w!("Platrium test"),
        ProviderVersion: w!("1"),
        ProviderId: GUID::from_u128(0x5b0c7c52_3f0e_4c0b_9d6a_0f6f4f1c2e71),
        ..Default::default()
    };
    let policies = CF_SYNC_POLICIES {
        StructSize: size_of::<CF_SYNC_POLICIES>() as u32,
        Hydration: CF_HYDRATION_POLICY {
            Primary: CF_HYDRATION_POLICY_FULL,
            ..Default::default()
        },
        Population: CF_POPULATION_POLICY {
            Primary: CF_POPULATION_POLICY_ALWAYS_FULL,
            ..Default::default()
        },
        InSync: CF_INSYNC_POLICY_TRACK_ALL,
        ..Default::default()
    };
    let callbacks = [
        CF_CALLBACK_REGISTRATION {
            Type: CF_CALLBACK_TYPE_FETCH_DATA,
            Callback: Some(fetch),
        },
        CF_CALLBACK_REGISTRATION {
            Type: CF_CALLBACK_TYPE_NOTIFY_FILE_CLOSE_COMPLETION,
            Callback: Some(closed),
        },
        CF_CALLBACK_REGISTRATION {
            Type: CF_CALLBACK_TYPE_NONE,
            Callback: None,
        },
    ];
    unsafe {
        CfRegisterSyncRoot(&folder.0, &registration, &policies, CF_REGISTER_FLAG_NONE)
            .expect("register");
        let context = &seen as *const Seen as *const c_void;
        folder.1 = Some(
            CfConnectSyncRoot(
                &folder.0,
                callbacks.as_ptr(),
                Some(context),
                CF_CONNECT_FLAG_REQUIRE_PROCESS_INFO,
            )
            .expect("connect"),
        );
    }

    let name: Vec<u16> = path.file_name().unwrap().encode_wide().chain([0]).collect();
    let id = b"1";
    let mut files = [CF_PLACEHOLDER_CREATE_INFO {
        RelativeFileName: PCWSTR(name.as_ptr()),
        FsMetadata: CF_FS_METADATA {
            BasicInfo: FILE_BASIC_INFO {
                CreationTime: TIME,
                LastAccessTime: TIME,
                LastWriteTime: TIME,
                ChangeTime: TIME,
                FileAttributes: FILE_ATTRIBUTE_NORMAL.0,
            },
            FileSize: CONTENT.len() as i64,
        },
        FileIdentity: id.as_ptr() as *const c_void,
        FileIdentityLength: id.len() as u32,
        Flags: CF_PLACEHOLDER_CREATE_FLAG_MARK_IN_SYNC,
        ..Default::default()
    }];
    unsafe { CfCreatePlaceholders(&folder.0, &mut files, CF_CREATE_FLAG_NONE, None) }
        .expect("create");
    files[0].Result.ok().expect("create the file");

    // It shows with its size, and nothing was fetched.
    assert_eq!(path.metadata().unwrap().len(), CONTENT.len() as u64);
    assert_eq!(seen.fetched.load(Ordering::SeqCst), 0);
    assert_eq!(state(&path), (0, true));
    assert_eq!(seen.fetched.load(Ordering::SeqCst), 0);

    // Another program opens it.
    let read = || {
        Command::new("cmd")
            .args(["/d", "/c", "type"])
            .arg(&path)
            .output()
            .unwrap()
    };
    let output = read();
    assert_eq!(
        output.stdout,
        CONTENT,
        "{}",
        String::from_utf8_lossy(&output.stderr)
    );
    assert_eq!(seen.fetched.load(Ordering::SeqCst), 1);
    assert_eq!(state(&path), (CONTENT.len() as i64, true));

    // The second time it comes from the disk.
    assert_eq!(read().stdout, CONTENT);
    assert_eq!(seen.fetched.load(Ordering::SeqCst), 1);

    // Another program changes it.
    let before = seen.closed.load(Ordering::SeqCst);
    let changed = Command::new("cmd")
        .raw_arg(format!("/d /c echo more>>\"{}\"", path.display()))
        .status()
        .unwrap();
    assert!(changed.success());
    assert!(!state(&path).1, "the edit was not noticed");
    let start = Instant::now();
    while seen.closed.load(Ordering::SeqCst) == before {
        assert!(
            start.elapsed() < Duration::from_secs(10),
            "nobody said that the file was closed"
        );
        std::thread::sleep(Duration::from_millis(50));
    }
}
