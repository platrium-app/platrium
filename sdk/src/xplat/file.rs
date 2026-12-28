#[cfg(not(target_arch = "wasm32"))]
use std::fs::File;
#[cfg(unix)]
use std::os::unix::fs::FileExt;

#[cfg(target_arch = "wasm32")]
use web_sys::File as WebFile;

#[cfg(not(target_arch = "wasm32"))]
use bytes::{Buf, BytesMut};
#[cfg(not(target_arch = "wasm32"))]
use futures::stream::{BoxStream, StreamExt};
#[cfg(not(target_arch = "wasm32"))]
use std::sync::Arc;
#[cfg(not(target_arch = "wasm32"))]
use tokio::sync::mpsc;

use bytes::Bytes;

#[cfg(target_arch = "wasm32")]
#[derive(Clone)]
pub enum BrowserFile {
    WebFile(WebFile),
    WriteStream(web_sys::WritableStream),
}

#[cfg(not(target_arch = "wasm32"))]
#[derive(Clone)]
pub enum NativeFile {
    File(Arc<File>),
    /// Whoever holds the other end takes what is written, in order.
    WriteStream(mpsc::Sender<Bytes>),
    ReadStream(Arc<ReadStream>),
}

/// Content of a known size that arrives once, from the start to the end. What was read stays in
/// memory until it is released, so within that it can be read like a file.
#[cfg(not(target_arch = "wasm32"))]
pub struct ReadStream {
    size: u64,
    state: tokio::sync::Mutex<ReadState>,
}

#[cfg(not(target_arch = "wasm32"))]
struct ReadState {
    content: BoxStream<'static, Result<Bytes, String>>,
    kept: BytesMut,
    /// Where `kept` starts in the content.
    start: u64,
    failed: Option<String>,
}

#[cfg(not(target_arch = "wasm32"))]
impl ReadStream {
    /// Reads until everything before `end` has arrived.
    async fn load(&self, end: u64) -> Result<(), String> {
        let mut state = self.state.lock().await;
        if let Some(e) = &state.failed {
            return Err(e.clone());
        }
        let loaded = self.receive(&mut state, end).await;
        state.failed = loaded.clone().err();
        loaded
    }

    async fn receive(&self, state: &mut ReadState, end: u64) -> Result<(), String> {
        loop {
            let arrived = state.start + state.kept.len() as u64;
            if arrived > self.size {
                return Err(format!("the content is longer than its {} bytes", self.size));
            }
            // At the end, nothing may follow.
            if arrived >= end && end < self.size {
                return Ok(());
            }
            match state.content.next().await {
                Some(Ok(bytes)) => state.kept.extend_from_slice(&bytes),
                Some(Err(e)) => return Err(e),
                None if arrived == self.size => return Ok(()),
                None => return Err(format!("the content ended after {arrived} of {} bytes", self.size)),
            }
        }
    }

    async fn read_exact_at(&self, offset: u64, size: usize) -> Result<Vec<u8>, String> {
        self.load(offset + size as u64).await?;
        let state = self.state.lock().await;
        let from = offset.checked_sub(state.start).ok_or("that part of the stream is gone")? as usize;
        state.kept.get(from..from + size).map(<[u8]>::to_vec).ok_or_else(|| "that is past the end of the stream".to_string())
    }

    async fn release(&self, end: u64) {
        let mut state = self.state.lock().await;
        let done = (end.saturating_sub(state.start) as usize).min(state.kept.len());
        state.kept.advance(done);
        state.start += done as u64;
    }
}

/// An open file, as a platform hands it to the SDK: a file descriptor, or a handle on Windows.
/// -1 is none.
#[cfg(unix)]
pub type Descriptor = i32;
#[cfg(windows)]
pub type Descriptor = i64;

/// For Rust programs. Whoever gets the descriptor has to close it.
#[cfg(unix)]
pub fn into_descriptor(file: File) -> Descriptor {
    std::os::fd::IntoRawFd::into_raw_fd(file)
}

#[cfg(windows)]
pub fn into_descriptor(file: File) -> Descriptor {
    std::os::windows::io::IntoRawHandle::into_raw_handle(file) as Descriptor
}

/// # Safety
/// The descriptor has to be open, and nobody else may use it from now on.
#[cfg(unix)]
pub unsafe fn from_descriptor(descriptor: Descriptor) -> File {
    unsafe { std::os::fd::FromRawFd::from_raw_fd(descriptor) }
}

/// # Safety
/// The descriptor has to be open, and nobody else may use it from now on.
#[cfg(windows)]
pub unsafe fn from_descriptor(descriptor: Descriptor) -> File {
    unsafe { std::os::windows::io::FromRawHandle::from_raw_handle(descriptor as _) }
}

#[cfg(unix)]
fn read_exact_at(file: &File, buffer: &mut [u8], offset: u64) -> std::io::Result<()> {
    file.read_exact_at(buffer, offset)
}

#[cfg(unix)]
fn write_all_at(file: &File, bytes: &[u8], offset: u64) -> std::io::Result<()> {
    file.write_all_at(bytes, offset)
}

#[cfg(windows)]
fn read_exact_at(file: &File, mut buffer: &mut [u8], mut offset: u64) -> std::io::Result<()> {
    use std::os::windows::fs::FileExt;
    while !buffer.is_empty() {
        match file.seek_read(buffer, offset)? {
            0 => return Err(std::io::ErrorKind::UnexpectedEof.into()),
            n => {
                buffer = &mut buffer[n..];
                offset += n as u64;
            }
        }
    }
    Ok(())
}

#[cfg(windows)]
fn write_all_at(file: &File, mut bytes: &[u8], mut offset: u64) -> std::io::Result<()> {
    use std::os::windows::fs::FileExt;
    while !bytes.is_empty() {
        match file.seek_write(bytes, offset)? {
            0 => return Err(std::io::ErrorKind::WriteZero.into()),
            n => {
                bytes = &bytes[n..];
                offset += n as u64;
            }
        }
    }
    Ok(())
}

#[derive(Clone)]
pub enum XPlatFile {
    #[cfg(not(target_arch = "wasm32"))]
    Native(NativeFile),

    #[cfg(target_arch = "wasm32")]
    Wasm(BrowserFile),
}

impl XPlatFile {
    #[cfg(not(target_arch = "wasm32"))]
    pub fn new(file: File) -> Self {
        XPlatFile::Native(NativeFile::File(Arc::new(file)))
    }

    /// Something to write to in order, and where it comes out.
    #[cfg(not(target_arch = "wasm32"))]
    pub fn new_write_stream() -> (Self, mpsc::Receiver<Bytes>) {
        let (sender, receiver) = mpsc::channel(1);
        (XPlatFile::Native(NativeFile::WriteStream(sender)), receiver)
    }

    #[cfg(not(target_arch = "wasm32"))]
    pub fn new_read_stream<S, E>(size: u64, content: S) -> Self
    where
        S: futures::Stream<Item = Result<Bytes, E>> + Send + 'static,
        E: std::fmt::Display,
    {
        let content = content.map(|r| r.map_err(|e| e.to_string())).fuse().boxed();
        let state = tokio::sync::Mutex::new(ReadState { content, kept: BytesMut::new(), start: 0, failed: None });
        XPlatFile::Native(NativeFile::ReadStream(Arc::new(ReadStream { size, state })))
    }

    /// Whether it can only be read or written in order.
    pub fn is_stream(&self) -> bool {
        match self {
            #[cfg(not(target_arch = "wasm32"))]
            XPlatFile::Native(file) => !matches!(file, NativeFile::File(_)),
            #[cfg(target_arch = "wasm32")]
            XPlatFile::Wasm(file) => matches!(file, BrowserFile::WriteStream(_)),
        }
    }

    /// Waits until a stream has delivered everything before `end`. A file has it already.
    #[cfg(not(target_arch = "wasm32"))]
    pub async fn load(&self, end: u64) -> Result<(), String> {
        match self {
            XPlatFile::Native(NativeFile::ReadStream(stream)) => stream.load(end).await,
            _ => Ok(()),
        }
    }

    /// Lets a stream forget everything before `end`.
    #[cfg(not(target_arch = "wasm32"))]
    pub async fn release(&self, end: u64) {
        if let XPlatFile::Native(NativeFile::ReadStream(stream)) = self {
            stream.release(end).await;
        }
    }

    #[cfg(target_arch = "wasm32")]
    pub fn new(file: WebFile) -> Self {
        XPlatFile::Wasm(BrowserFile::WebFile(file))
    }

    #[cfg(target_arch = "wasm32")]
    pub fn new_write_stream(stream: web_sys::WritableStream) -> Self {
        XPlatFile::Wasm(BrowserFile::WriteStream(stream))
    }

    pub fn size(&self) -> u64 {
        match self {
            #[cfg(not(target_arch = "wasm32"))]
            XPlatFile::Native(file) => match file {
                NativeFile::File(file) => file.metadata().map(|m| m.len()).unwrap_or(0),
                NativeFile::ReadStream(stream) => stream.size,
                NativeFile::WriteStream(_) => 0,
            },
            #[cfg(target_arch = "wasm32")]
            XPlatFile::Wasm(browser_file) => match browser_file {
                BrowserFile::WebFile(file) => file.size() as u64,
                BrowserFile::WriteStream(_) => 0,
            },
        }
    }

    pub async fn read_exact_at(&self, offset: u64, size: usize) -> Result<Vec<u8>, String> {
        match self {
            #[cfg(not(target_arch = "wasm32"))]
            XPlatFile::Native(file) => match file {
                NativeFile::File(file) => {
                    let mut buffer: Vec<u8> = vec![0; size];
                    read_exact_at(file, &mut buffer, offset).map_err(|e| e.to_string())?;
                    Ok(buffer)
                }
                NativeFile::ReadStream(stream) => stream.read_exact_at(offset, size).await,
                NativeFile::WriteStream(_) => Err("Cannot read from a Write Stream".to_string()),
            },

            #[cfg(target_arch = "wasm32")]
            XPlatFile::Wasm(browser_file) => match browser_file {
                BrowserFile::WriteStream(_) => Err("Cannot read from a Write Stream".to_string()),
                BrowserFile::WebFile(file) => {
                    use wasm_bindgen::JsCast;
                    let blob = file
                        .slice_with_f64_and_f64(offset as f64, (offset + size as u64) as f64)
                        .map_err(|_| "Failed to slice blob".to_string())?;

                    let promise = blob.array_buffer();
                    let future = wasm_bindgen_futures::JsFuture::from(promise);
                    let js_val = future
                        .await
                        .map_err(|_| "Failed to read array buffer".to_string())?;

                    let array_buffer = js_val.unchecked_into::<js_sys::ArrayBuffer>();
                    let uint8_array = js_sys::Uint8Array::new(&array_buffer);
                    let mut buffer = vec![0; size];
                    uint8_array.copy_to(&mut buffer);

                    Ok(buffer)
                }
            },
        }
    }

    #[cfg(not(target_arch = "wasm32"))]
    pub async fn write_exact_at(&self, offset: u64, bytes: &[u8]) -> Result<(), String> {
        match self {
            XPlatFile::Native(NativeFile::File(file)) => {
                write_all_at(file, bytes, offset).map_err(|e| e.to_string())
            }
            XPlatFile::Native(_) => Err("Cannot write to any place in a stream".to_string()),
        }
    }

    /// Writes what comes next to a stream. Returns once the other end took it.
    pub async fn write_sequentially(&self, bytes: Bytes) -> Result<(), String> {
        match self {
            #[cfg(not(target_arch = "wasm32"))]
            XPlatFile::Native(NativeFile::WriteStream(sender)) => {
                let gone = || "nobody reads the stream any more".to_string();
                sender.send(bytes).await.map_err(|_| gone())?;
                // There is room for one, so there is room again when it was taken.
                sender.reserve().await.map(drop).map_err(|_| gone())
            }
            #[cfg(not(target_arch = "wasm32"))]
            XPlatFile::Native(_) => Err("Not a Write Stream".to_string()),
            #[cfg(target_arch = "wasm32")]
            XPlatFile::Wasm(browser_file) => match browser_file {
                BrowserFile::WebFile(_) => {
                    Err("Cannot write to a read-only WebFile. Use a Stream.".to_string())
                }

                BrowserFile::WriteStream(stream) => {
                    let writer = stream
                        .get_writer()
                        .map_err(|_| "Failed to get WritableStreamDefaultWriter".to_string())?;

                    let uint8_array = js_sys::Uint8Array::new_with_length(bytes.len() as u32);
                    uint8_array.copy_from(&bytes);

                    let promise = writer.write_with_chunk(&uint8_array);
                    wasm_bindgen_futures::JsFuture::from(promise)
                        .await
                        .map_err(|_| "JS stream write promise rejected".to_string())?;

                    writer.release_lock();
                    Ok(())
                }
            },
        }
    }

    pub async fn get_mime_type(&self) -> String {
        let size = std::cmp::min(self.size(), 4096) as usize;
        self.read_exact_at(0, size)
            .await
            .ok()
            .and_then(|buffer| infer::get(&buffer).map(|k| k.mime_type().to_string()))
            .unwrap_or_else(|| "application/octet-stream".to_string())
    }
}
