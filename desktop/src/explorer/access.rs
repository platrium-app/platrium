//! Folders to which the user can't add anything. Windows asks us before something is renamed or
//! deleted, but not before something new is made, so the folder itself has to refuse that.

use std::ffi::c_void;
use std::fs::{File, OpenOptions};
use std::io;
use std::os::windows::fs::OpenOptionsExt;
use std::path::Path;

use windows::Win32::Foundation::{HLOCAL, LocalFree};
use windows::Win32::Security::Authorization::{DENY_ACCESS, EXPLICIT_ACCESS_W, SetEntriesInAclW, TRUSTEE_IS_SID, TRUSTEE_IS_USER, TRUSTEE_W};
use windows::Win32::Security::{
    ACCESS_DENIED_ACE, ACL, DACL_SECURITY_INFORMATION, DeleteAce, EqualSid, GetAce, GetKernelObjectSecurity, GetSecurityDescriptorDacl,
    InitializeSecurityDescriptor, NO_INHERITANCE, PSECURITY_DESCRIPTOR, PSID, SECURITY_DESCRIPTOR, SetKernelObjectSecurity, SetSecurityDescriptorDacl,
};
use windows::Win32::Storage::FileSystem::{FILE_ADD_FILE, FILE_ADD_SUBDIRECTORY, FILE_FLAG_BACKUP_SEMANTICS, READ_CONTROL, WRITE_DAC};
use windows::core::{BOOL, PWSTR, Result};

use super::cloud::{handle, with_user};

const ADDING: u32 = FILE_ADD_FILE.0 | FILE_ADD_SUBDIRECTORY.0;
const DENIED: u8 = 1; // ACCESS_DENIED_ACE_TYPE
const REVISION: u32 = 1; // SECURITY_DESCRIPTOR_REVISION

pub fn lock(folder: &Path) -> io::Result<()> {
    unlock(folder)?;
    let folder = open(folder)?;
    Ok(change(&folder, |acl, user| unsafe {
        let trustee = TRUSTEE_W { TrusteeForm: TRUSTEE_IS_SID, TrusteeType: TRUSTEE_IS_USER, ptstrName: PWSTR(user.0 as *mut u16), ..Default::default() };
        let entry = EXPLICIT_ACCESS_W { grfAccessPermissions: ADDING, grfAccessMode: DENY_ACCESS, grfInheritance: NO_INHERITANCE, Trustee: trustee };
        let mut new = std::ptr::null_mut();
        SetEntriesInAclW(Some(&[entry]), Some(acl), &mut new).ok()?;
        let done = write(&folder, new);
        LocalFree(Some(HLOCAL(new as *mut c_void)));
        done
    })?)
}

/// Returns whether it was locked.
pub fn unlock(folder: &Path) -> io::Result<bool> {
    let folder = open(folder)?;
    Ok(change(&folder, |acl, user| unsafe {
        let mut is_locked = false;
        for index in (0..(*acl).AceCount as u32).rev() {
            let mut entry = std::ptr::null_mut();
            GetAce(acl, index, &mut entry)?;
            let entry = &*(entry as *const ACCESS_DENIED_ACE);
            // The others were not made here.
            if entry.Header.AceType == DENIED && entry.Mask == ADDING && EqualSid(PSID(&raw const entry.SidStart as *mut c_void), user).is_ok() {
                DeleteAce(acl, index)?;
                is_locked = true;
            }
        }
        if is_locked {
            write(&folder, acl)?;
        }
        Ok(is_locked)
    })?)
}

fn open(folder: &Path) -> io::Result<File> {
    OpenOptions::new().access_mode(READ_CONTROL.0 | WRITE_DAC.0).custom_flags(FILE_FLAG_BACKUP_SEMANTICS.0).open(folder)
}

/// Calls with a copy of who may do what in the folder, and who we are.
fn change<T>(folder: &File, then: impl FnOnce(*mut ACL, PSID) -> Result<T>) -> Result<T> {
    let (what, mut needed) = (DACL_SECURITY_INFORMATION.0, 0);
    unsafe {
        // It only says how much room it needs.
        let _ = GetKernelObjectSecurity(handle(folder), what, None, 0, &mut needed);
        let mut buffer = vec![0u64; (needed as usize).div_ceil(8)];
        let descriptor = PSECURITY_DESCRIPTOR(buffer.as_mut_ptr() as *mut c_void);
        GetKernelObjectSecurity(handle(folder), what, Some(descriptor), needed, &mut needed)?;
        let (mut is_there, mut is_default, mut acl) = (BOOL(0), BOOL(0), std::ptr::null_mut());
        GetSecurityDescriptorDacl(descriptor, &mut is_there, &mut acl, &mut is_default)?;
        if acl.is_null() {
            // Everybody may do everything, as on disks that don't know of users.
            return Err(io::Error::from(io::ErrorKind::Unsupported).into());
        }
        with_user(|user| then(acl, user))
    }
}

/// Only for the folder, and not for what is in it.
fn write(folder: &File, acl: *const ACL) -> Result<()> {
    let mut descriptor = SECURITY_DESCRIPTOR::default();
    let descriptor = PSECURITY_DESCRIPTOR(&raw mut descriptor as *mut c_void);
    unsafe {
        InitializeSecurityDescriptor(descriptor, REVISION)?;
        SetSecurityDescriptorDacl(descriptor, true, Some(acl), false)?;
        SetKernelObjectSecurity(handle(folder), DACL_SECURITY_INFORMATION, descriptor)
    }
}
