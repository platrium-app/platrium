//! What Windows has for files that are somewhere else: the Cloud Files API.

use std::ffi::c_void;
use std::fs::{self, File, OpenOptions};
use std::io::{self, ErrorKind};
use std::mem::offset_of;
use std::os::windows::fs::{MetadataExt, OpenOptionsExt};
use std::os::windows::io::AsRawHandle;
use std::path::{Path, PathBuf};

use windows::Security::Cryptography::{BinaryStringEncoding, CryptographicBuffer};
use windows::Storage::Provider::{
    StorageProviderHardlinkPolicy, StorageProviderHydrationPolicy, StorageProviderHydrationPolicyModifier, StorageProviderInSyncPolicy,
    StorageProviderPopulationPolicy, StorageProviderSyncRootInfo, StorageProviderSyncRootManager,
};
use windows::Storage::StorageFolder;
use windows::Win32::Foundation::{HANDLE, HLOCAL, LocalFree, NTSTATUS, STATUS_SUCCESS};
use windows::Win32::Security::Authorization::ConvertSidToStringSidW;
use windows::Win32::Security::{GetTokenInformation, TOKEN_USER, TokenUser};
use windows::Win32::Storage::CloudFilters::*;
use windows::Win32::Storage::FileSystem::{
    FILE_ATTRIBUTE_DIRECTORY, FILE_ATTRIBUTE_PINNED, FILE_ATTRIBUTE_READONLY, FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS, FILE_ATTRIBUTE_RECALL_ON_OPEN,
    FILE_ATTRIBUTE_UNPINNED, FILE_BASIC_INFO, FILE_FLAG_BACKUP_SEMANTICS, FILE_READ_ATTRIBUTES, MOVE_FILE_FLAGS, MoveFileExW,
    WRITE_DAC,
};
use windows::core::{GUID, HSTRING, PCWSTR, PWSTR, w};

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

/// What Windows calls the account.
fn sync_root_id(account: &str) -> windows::core::Result<HSTRING> {
    let mut buffer = [0u64; 32];
    let mut text = PWSTR::null();
    let sid = unsafe {
        // The token of this program.
        GetTokenInformation(HANDLE(-4isize as *mut c_void), TokenUser, Some(buffer.as_mut_ptr() as *mut c_void), size_of_val(&buffer) as u32, &mut 0)?;
        ConvertSidToStringSidW((*(buffer.as_ptr() as *const TOKEN_USER)).User.Sid, &mut text)?;
        let sid = text.to_string();
        LocalFree(Some(HLOCAL(text.0 as *mut c_void)));
        sid?
    };
    Ok(format!("Platrium!{sid}!{account}").into())
}

/// Tells Windows that what is in this folder comes from us, and that Explorer should show the
/// folder on the left, with a status for each file.
pub fn register(root: &Path, account: &str, name: &str) -> windows::core::Result<()> {
    let info = StorageProviderSyncRootInfo::new()?;
    info.SetId(&sync_root_id(account)?)?;
    info.SetContext(&CryptographicBuffer::ConvertStringToBinary(&account.into(), BinaryStringEncoding::Utf8)?)?;
    info.SetPath(&StorageFolder::GetFolderFromPathAsync(&root.into())?.join()?)?;
    info.SetDisplayNameResource(&name.into())?;
    let app = std::env::current_exe().ok().map(|exe| exe.with_file_name("platrium-desktop.exe")).filter(|app| app.exists());
    // Without the app, the cloud that Windows has.
    let icon = app.map_or(r"%SystemRoot%\system32\imageres.dll,-1043".into(), |app| format!("{},0", app.display()));
    info.SetIconResource(&icon.into())?;
    info.SetHydrationPolicy(StorageProviderHydrationPolicy::Progressive)?;
    info.SetHydrationPolicyModifier(StorageProviderHydrationPolicyModifier::AutoDehydrationAllowed)?;
    info.SetPopulationPolicy(StorageProviderPopulationPolicy::Full)?;
    info.SetInSyncPolicy(StorageProviderInSyncPolicy::FileLastWriteTime)?;
    info.SetHardlinkPolicy(StorageProviderHardlinkPolicy::None)?;
    info.SetShowSiblingsAsGroup(false)?;
    info.SetAllowPinning(true)?;
    info.SetVersion(&env!("CARGO_PKG_VERSION").into())?;
    info.SetProviderId(PROVIDER)?;
    StorageProviderSyncRootManager::Register(&info)
}

/// The same without anything to see in Explorer, if Windows doesn't allow that.
pub fn register_plain(root: &Path) -> windows::core::Result<()> {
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

pub fn unregister(root: &Path, account: &str) {
    // It is one of the two.
    let _ = sync_root_id(account).and_then(|id| StorageProviderSyncRootManager::Unregister(&id));
    let _ = unsafe { CfUnregisterSyncRoot(&HSTRING::from(root)) };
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

/// What the user wants, as Windows keeps it with a file or folder.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Wish {
    /// To have it here always.
    Keep,
    /// To have the room that it takes.
    Free,
    Nothing,
}

/// The folder of an account.
#[derive(Clone)]
pub struct Root(pub PathBuf);

impl Root {
    fn open(&self, path: &Path, alone: bool) -> io::Result<File> {
        let mut options = OpenOptions::new();
        options.access_mode(FILE_READ_ATTRIBUTES.0 | WRITE_DAC.0).custom_flags(FILE_FLAG_BACKUP_SEMANTICS.0);
        if alone {
            options.share_mode(0);
        }
        options.open(self.0.join(path))
    }

    pub fn wish(&self, path: &Path) -> io::Result<Wish> {
        let attributes = fs::symlink_metadata(self.0.join(path))?.file_attributes();
        Ok(match (attributes & FILE_ATTRIBUTE_PINNED.0 != 0, attributes & FILE_ATTRIBUTE_UNPINNED.0 != 0) {
            (true, _) => Wish::Keep,
            (_, true) => Wish::Free,
            _ => Wish::Nothing,
        })
    }

    /// Notes that something is kept here, or not any more.
    pub fn set_kept(&self, path: &Path, keep: bool) -> io::Result<()> {
        Ok(set_pin(&self.open(path, false)?, keep)?)
    }

    /// Whether all of a file is here.
    pub fn is_here(&self, path: &Path) -> io::Result<bool> {
        let away = FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS.0 | FILE_ATTRIBUTE_RECALL_ON_OPEN.0;
        Ok(fs::symlink_metadata(self.0.join(path))?.file_attributes() & away == 0)
    }

    /// Waits until all of a file is here. Windows asks us for what is missing.
    pub fn fetch(&self, path: &Path) -> io::Result<()> {
        Ok(unsafe { CfHydratePlaceholder(handle(&self.open(path, false)?), 0, -1, CF_HYDRATE_FLAG_NONE, None) }?)
    }

    /// Takes the contents of a file away from here, unless somebody uses it.
    pub fn free(&self, path: &Path) -> io::Result<()> {
        if !self.is_here(path)? || !state(&self.0.join(path))?.1 {
            return Ok(());
        }
        Ok(unsafe { CfDehydratePlaceholder(handle(&self.open(path, true)?), 0, -1, CF_DEHYDRATE_FLAG_NONE, None) }?)
    }

    /// Everything in a folder is there, so Windows doesn't have to ask.
    pub fn set_listed(&self, path: &Path) -> io::Result<()> {
        let folder = self.open(path, false)?;
        Ok(unsafe { CfUpdatePlaceholder(handle(&folder), None, None, 0, None, CF_UPDATE_FLAG_DISABLE_ON_DEMAND_POPULATION, None, None) }?)
    }
}

fn set_pin(file: &File, keep: bool) -> windows::core::Result<()> {
    let state = if keep { CF_PIN_STATE_PINNED } else { CF_PIN_STATE_UNSPECIFIED };
    unsafe { CfSetPinState(handle(file), state, CF_SET_PIN_FLAG_NONE, None) }
}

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
        let file = self.open(path, true)?;
        // Windows doesn't let go of the contents of what is kept. The new ones are fetched later.
        let is_kept = self.wish(path)? == Wish::Keep;
        if is_kept {
            set_pin(&file, false)?;
        }
        let identity = Identity::bytes(id, item);
        // Not if somebody changed it here.
        let flags = CF_UPDATE_FLAG_VERIFY_IN_SYNC | CF_UPDATE_FLAG_MARK_IN_SYNC | CF_UPDATE_FLAG_DEHYDRATE;
        let identity_start = Some(identity.as_ptr() as *const c_void);
        let updated = unsafe { CfUpdatePlaceholder(handle(&file), Some(&about(item)), identity_start, identity.len() as u32, None, flags, None, None) };
        if is_kept {
            set_pin(&file, true)?;
        }
        Ok(updated?)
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
