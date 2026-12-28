//! What Windows has for files that are somewhere else: the Cloud Files API.

use std::ffi::c_void;
use std::fs::{self, File, OpenOptions};
use std::io::{self, ErrorKind};
use std::mem::offset_of;
use std::os::windows::fs::OpenOptionsExt;
use std::os::windows::io::AsRawHandle;
use std::path::{Path, PathBuf};

use windows::Win32::Foundation::{HANDLE, NTSTATUS, STATUS_SUCCESS};
use windows::Win32::Storage::CloudFilters::*;
use windows::Win32::Storage::FileSystem::{
    FILE_ATTRIBUTE_DIRECTORY, FILE_ATTRIBUTE_READONLY, FILE_BASIC_INFO, FILE_FLAG_BACKUP_SEMANTICS, FILE_READ_ATTRIBUTES, MOVE_FILE_FLAGS, MoveFileExW,
    WRITE_DAC,
};
use windows::core::{GUID, HSTRING, PCWSTR, w};

use super::shown::{Disk, Item, Removed};

const PROVIDER: GUID = GUID::from_u128(0x1d0a4f0e_7c55_4d0f_a0a4_52f1a6a7c0b3);
/// How many items are handed over at once.
const AT_ONCE: usize = 500;

/// What Windows keeps for us with an item and says when it asks for its contents.
pub struct Identity {
    pub id: String,
    pub version: Option<String>,
}

impl Identity {
    fn bytes(id: &str, item: &Item) -> Vec<u8> {
        format!("{id}\n{}", item.version.as_deref().unwrap_or_default()).into_bytes()
    }

    fn parse(bytes: &[u8]) -> Option<Self> {
        let (id, version) = std::str::from_utf8(bytes).ok()?.split_once('\n')?;
        Some(Self { id: id.into(), version: Some(version.to_string()).filter(|v| !v.is_empty()) })
    }

    /// # Safety
    /// It has to be from Windows, which keeps it valid during the call.
    pub unsafe fn of(info: &CF_CALLBACK_INFO) -> Option<Self> {
        if info.FileIdentity.is_null() {
            return None;
        }
        Self::parse(unsafe { std::slice::from_raw_parts(info.FileIdentity as *const u8, info.FileIdentityLength as usize) })
    }
}

fn about(item: &Item) -> CF_FS_METADATA {
    // In steps of 100 nanoseconds since 1601.
    let time = |milliseconds: i64| (milliseconds.max(0) + 11_644_473_600_000) * 10_000;
    let updated = time(item.updated);
    CF_FS_METADATA {
        BasicInfo: FILE_BASIC_INFO {
            CreationTime: time(item.created),
            LastAccessTime: updated,
            LastWriteTime: updated,
            ChangeTime: updated,
            // Changes here wouldn't reach the server yet.
            FileAttributes: if item.is_folder { FILE_ATTRIBUTE_DIRECTORY.0 } else { FILE_ATTRIBUTE_READONLY.0 },
        },
        FileSize: item.size as i64,
    }
}

/// Calls with what Windows needs to make these items, all in the same folder.
fn with_new<T>(items: &[(&str, &Item)], then: impl FnOnce(&mut [CF_PLACEHOLDER_CREATE_INFO]) -> T) -> T {
    let kept: Vec<_> = items.iter().map(|(id, item)| (HSTRING::from(&item.name), Identity::bytes(id, item), about(item))).collect();
    let mut new: Vec<_> = kept
        .iter()
        .map(|(name, identity, about)| CF_PLACEHOLDER_CREATE_INFO {
            RelativeFileName: PCWSTR(name.as_ptr()),
            FsMetadata: *about,
            FileIdentity: identity.as_ptr() as *const c_void,
            FileIdentityLength: identity.len() as u32,
            Flags: CF_PLACEHOLDER_CREATE_FLAG_MARK_IN_SYNC,
            ..Default::default()
        })
        .collect();
    then(&mut new)
}

/// Tells Windows that what is in this folder comes from us.
pub fn register(root: &Path) -> windows::core::Result<()> {
    let registration = CF_SYNC_REGISTRATION {
        StructSize: size_of::<CF_SYNC_REGISTRATION>() as u32,
        ProviderName: w!("Platrium"),
        ProviderVersion: w!("1"),
        ProviderId: PROVIDER,
        ..Default::default()
    };
    let policies = CF_SYNC_POLICIES {
        StructSize: size_of::<CF_SYNC_POLICIES>() as u32,
        // A program gets the start of a file before the rest is there.
        Hydration: CF_HYDRATION_POLICY { Primary: CF_HYDRATION_POLICY_PROGRESSIVE, Modifier: CF_HYDRATION_POLICY_MODIFIER_AUTO_DEHYDRATION_ALLOWED },
        Population: CF_POPULATION_POLICY { Primary: CF_POPULATION_POLICY_FULL, ..Default::default() },
        InSync: CF_INSYNC_POLICY_TRACK_FILE_LAST_WRITE_TIME,
        ..Default::default()
    };
    let register = |flags| unsafe { CfRegisterSyncRoot(&HSTRING::from(root), &registration, &policies, flags | CF_REGISTER_FLAG_DISABLE_ON_DEMAND_POPULATION_ON_ROOT) };
    register(CF_REGISTER_FLAG_NONE).or_else(|_| register(CF_REGISTER_FLAG_UPDATE))
}

pub fn unregister(root: &Path) -> windows::core::Result<()> {
    unsafe { CfUnregisterSyncRoot(&HSTRING::from(root)) }
}

pub type Callback = unsafe extern "system" fn(*const CF_CALLBACK_INFO, *const CF_CALLBACK_PARAMETERS);

/// `context` has to stay valid until `disconnect` returns.
pub fn connect(root: &Path, callbacks: &[(CF_CALLBACK_TYPE, Callback)], context: *const c_void) -> windows::core::Result<CF_CONNECTION_KEY> {
    let mut table: Vec<_> = callbacks.iter().map(|(kind, callback)| CF_CALLBACK_REGISTRATION { Type: *kind, Callback: Some(*callback) }).collect();
    table.push(CF_CALLBACK_REGISTRATION { Type: CF_CALLBACK_TYPE_NONE, Callback: None });
    unsafe { CfConnectSyncRoot(&HSTRING::from(root), table.as_ptr(), Some(context), CF_CONNECT_FLAG_REQUIRE_PROCESS_INFO) }
}

pub fn disconnect(key: CF_CONNECTION_KEY) {
    let _ = unsafe { CfDisconnectSyncRoot(key) };
}

/// A question from Windows that is answered later, from any thread.
#[derive(Clone, Copy)]
pub struct Question {
    connection: CF_CONNECTION_KEY,
    transfer: i64,
    request: i64,
}

impl Question {
    pub fn new(info: &CF_CALLBACK_INFO) -> Self {
        Self { connection: info.ConnectionKey, transfer: info.TransferKey, request: info.RequestKey }
    }

    fn answer<T>(&self, kind: CF_OPERATION_TYPE, answer: CF_OPERATION_PARAMETERS_0) -> windows::core::Result<()> {
        let operation = CF_OPERATION_INFO {
            StructSize: size_of::<CF_OPERATION_INFO>() as u32,
            Type: kind,
            ConnectionKey: self.connection,
            TransferKey: self.transfer,
            RequestKey: self.request,
            ..Default::default()
        };
        let size = offset_of!(CF_OPERATION_PARAMETERS, Anonymous) + size_of::<T>();
        let mut parameters = CF_OPERATION_PARAMETERS { ParamSize: size as u32, Anonymous: answer };
        unsafe { CfExecute(&operation, &mut parameters) }
    }

    /// Fails if nobody waits for it any more.
    pub fn send(&self, offset: u64, content: &[u8]) -> windows::core::Result<()> {
        let data = CF_OPERATION_PARAMETERS_0_0 {
            CompletionStatus: STATUS_SUCCESS,
            Buffer: content.as_ptr() as *const c_void,
            Offset: offset as i64,
            Length: content.len() as i64,
            ..Default::default()
        };
        self.answer::<CF_OPERATION_PARAMETERS_0_0>(CF_OPERATION_TYPE_TRANSFER_DATA, CF_OPERATION_PARAMETERS_0 { TransferData: data })
    }

    pub fn fail_content(&self, offset: u64, length: u64, why: NTSTATUS) {
        let data = CF_OPERATION_PARAMETERS_0_0 { CompletionStatus: why, Offset: offset as i64, Length: length as i64, ..Default::default() };
        let _ = self.answer::<CF_OPERATION_PARAMETERS_0_0>(CF_OPERATION_TYPE_TRANSFER_DATA, CF_OPERATION_PARAMETERS_0 { TransferData: data });
    }

    /// Says what is in a folder. Windows doesn't ask for it again.
    pub fn send_items(&self, items: &[(&str, &Item)]) -> windows::core::Result<()> {
        let mut parts: Vec<_> = items.chunks(AT_ONCE).collect();
        if parts.is_empty() {
            parts.push(&[]);
        }
        let last = parts.len() - 1;
        for (index, part) in parts.into_iter().enumerate() {
            with_new(part, |new| {
                let is_last = index == last;
                let placeholders = CF_OPERATION_PARAMETERS_0_4 {
                    Flags: if is_last {
                        CF_OPERATION_TRANSFER_PLACEHOLDERS_FLAG_DISABLE_ON_DEMAND_POPULATION
                    } else {
                        CF_OPERATION_TRANSFER_PLACEHOLDERS_FLAG_NONE
                    },
                    CompletionStatus: STATUS_SUCCESS,
                    PlaceholderTotalCount: items.len() as i64,
                    PlaceholderArray: if new.is_empty() { std::ptr::null_mut() } else { new.as_mut_ptr() },
                    PlaceholderCount: new.len() as u32,
                    EntriesProcessed: 0,
                };
                self.answer::<CF_OPERATION_PARAMETERS_0_4>(
                    CF_OPERATION_TYPE_TRANSFER_PLACEHOLDERS,
                    CF_OPERATION_PARAMETERS_0 { TransferPlaceholders: placeholders },
                )
            })?;
        }
        Ok(())
    }

    /// The next time, Windows asks again.
    pub fn fail_items(&self, why: NTSTATUS) {
        let placeholders = CF_OPERATION_PARAMETERS_0_4 { CompletionStatus: why, ..Default::default() };
        let _ = self.answer::<CF_OPERATION_PARAMETERS_0_4>(
            CF_OPERATION_TYPE_TRANSFER_PLACEHOLDERS,
            CF_OPERATION_PARAMETERS_0 { TransferPlaceholders: placeholders },
        );
    }

    pub fn allow_rename(&self, status: NTSTATUS) {
        let answer = CF_OPERATION_PARAMETERS_0_6 { CompletionStatus: status, ..Default::default() };
        let _ = self.answer::<CF_OPERATION_PARAMETERS_0_6>(CF_OPERATION_TYPE_ACK_RENAME, CF_OPERATION_PARAMETERS_0 { AckRename: answer });
    }

    pub fn allow_delete(&self, status: NTSTATUS) {
        let answer = CF_OPERATION_PARAMETERS_0_7 { CompletionStatus: status, ..Default::default() };
        let _ = self.answer::<CF_OPERATION_PARAMETERS_0_7>(CF_OPERATION_TYPE_ACK_DELETE, CF_OPERATION_PARAMETERS_0 { AckDelete: answer });
    }
}

fn handle(file: &File) -> HANDLE {
    HANDLE(file.as_raw_handle())
}

/// What Windows knows about a file or folder, without fetching anything. Fails if it isn't ours.
fn state(path: &Path) -> io::Result<(Identity, bool)> {
    let file = OpenOptions::new().access_mode(FILE_READ_ATTRIBUTES.0).custom_flags(FILE_FLAG_BACKUP_SEMANTICS.0).open(path)?;
    let mut buffer = [0u64; 640];
    unsafe {
        CfGetPlaceholderInfo(handle(&file), CF_PLACEHOLDER_INFO_STANDARD, buffer.as_mut_ptr() as *mut c_void, size_of_val(&buffer) as u32, None)?;
        let info = &*(buffer.as_ptr() as *const CF_PLACEHOLDER_STANDARD_INFO);
        let start = (buffer.as_ptr() as *const u8).add(offset_of!(CF_PLACEHOLDER_STANDARD_INFO, FileIdentity));
        let identity = Identity::parse(std::slice::from_raw_parts(start, info.FileIdentityLength as usize)).ok_or(ErrorKind::InvalidData)?;
        Ok((identity, info.InSyncState == CF_IN_SYNC_STATE_IN_SYNC && info.ModifiedDataSize == 0))
    }
}

/// The folder of an account.
pub struct Root(pub PathBuf);

impl Disk for Root {
    fn create(&self, path: &Path, id: &str, item: &Item) -> io::Result<()> {
        let path = self.0.join(path);
        let folder = HSTRING::from(path.parent().ok_or(ErrorKind::InvalidInput)?);
        with_new(&[(id, item)], |new| {
            unsafe { CfCreatePlaceholders(&folder, new, CF_CREATE_FLAG_NONE, None) }?;
            Ok(new[0].Result.ok()?)
        })
    }

    fn is_ours(&self, path: &Path, id: &str) -> bool {
        state(&self.0.join(path)).is_ok_and(|(identity, _)| identity.id == id)
    }

    fn update(&self, path: &Path, id: &str, item: &Item) -> io::Result<()> {
        // Nobody else may have it open, because its contents change under them.
        let file = OpenOptions::new().access_mode(FILE_READ_ATTRIBUTES.0 | WRITE_DAC.0).share_mode(0).open(self.0.join(path))?;
        let identity = Identity::bytes(id, item);
        // Not if somebody changed it here.
        let flags = CF_UPDATE_FLAG_VERIFY_IN_SYNC | CF_UPDATE_FLAG_MARK_IN_SYNC | CF_UPDATE_FLAG_DEHYDRATE;
        let identity_start = Some(identity.as_ptr() as *const c_void);
        Ok(unsafe { CfUpdatePlaceholder(handle(&file), Some(&about(item)), identity_start, identity.len() as u32, None, flags, None, None) }?)
    }

    fn rename(&self, from: &Path, to: &Path) -> io::Result<()> {
        let (from, to) = (HSTRING::from(self.0.join(from).as_path()), HSTRING::from(self.0.join(to).as_path()));
        // Without permission to replace anything.
        Ok(unsafe { MoveFileExW(&from, &to, MOVE_FILE_FLAGS(0)) }?)
    }

    fn remove(&self, path: &Path, is_folder: bool) -> io::Result<Removed> {
        let path = self.0.join(path);
        if is_folder {
            return match fs::remove_dir(&path) {
                Err(e) if e.kind() == ErrorKind::DirectoryNotEmpty => Ok(Removed::Kept),
                removed => removed.map(|()| Removed::Yes),
            };
        }
        match state(&path) {
            Ok((_, true)) => {}
            Err(e) if e.kind() == ErrorKind::NotFound => return Err(e),
            // Changed here, or something else took its place.
            _ => return Ok(Removed::Kept),
        }
        let mut permissions = fs::metadata(&path)?.permissions();
        #[allow(clippy::permissions_set_readonly_false)] // That is only about Unix.
        permissions.set_readonly(false);
        fs::set_permissions(&path, permissions)?;
        fs::remove_file(&path).map(|()| Removed::Yes)
    }
}
