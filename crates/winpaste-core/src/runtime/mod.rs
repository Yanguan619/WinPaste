//! Minimal application runtime that replaced Tauri in the engine.
//!
//! The UI is the Go/mygo process; this runtime only owns the process state map,
//! the async executor and the Win32 message loop the hooks need.

pub mod shortcut;

use std::any::{Any, TypeId};
use std::future::Future;
use std::ops::Deref;
use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex, OnceLock};

#[cfg(windows)]
use windows::Win32::Foundation::{LPARAM, WPARAM};
#[cfg(windows)]
use windows::Win32::System::Threading::GetCurrentThreadId;
#[cfg(windows)]
use windows::Win32::UI::WindowsAndMessaging::{
    DispatchMessageW, GetMessageW, PeekMessageW, PostThreadMessageW, TranslateMessage, MSG,
    PM_NOREMOVE, WM_QUIT,
};

static MAIN_THREAD_ID: OnceLock<u32> = OnceLock::new();
static ASYNC_RUNTIME: OnceLock<tokio::runtime::Runtime> = OnceLock::new();
static IN_PROCESS_HOST: AtomicBool = AtomicBool::new(false);

type StateEntry = &'static (dyn Any + Send + Sync);

pub struct Runtime {
    states: Mutex<std::collections::HashMap<TypeId, StateEntry>>,
}

#[derive(Clone)]
pub struct AppHandle {
    inner: Arc<Runtime>,
}

pub struct App {
    handle: AppHandle,
}

/// A reference to one managed state, mirroring the shape the commands used
/// with Tauri (`State<'_, T>`, `Deref`, `inner()`).
pub struct State<'a, T: 'static> {
    value: &'a T,
}

impl<'a, T> Clone for State<'a, T> {
    fn clone(&self) -> Self {
        *self
    }
}

impl<'a, T> Copy for State<'a, T> {}

impl<'a, T> Deref for State<'a, T> {
    type Target = T;

    fn deref(&self) -> &T {
        self.value
    }
}

impl<'a, T> State<'a, T> {
    pub fn inner(self) -> &'a T {
        self.value
    }
}

pub struct PackageInfo {
    pub version: String,
}

#[derive(Clone, Copy)]
pub struct PathResolver;

impl PathResolver {
    pub fn app_data_dir(&self) -> std::io::Result<PathBuf> {
        let base = std::env::var_os("APPDATA")
            .map(PathBuf::from)
            .or_else(|| {
                std::env::var_os("LOCALAPPDATA")
                    .map(PathBuf::from)
                    .map(|p| p.join("Programs"))
            })
            .or_else(|| std::env::var_os("HOME").map(|p| PathBuf::from(p).join(".local/share")))
            .ok_or_else(|| std::io::Error::new(std::io::ErrorKind::NotFound, "no app data dir"))?;
        Ok(base.join("com.winpaste.app"))
    }
}

impl AppHandle {
    pub fn manage<T: Send + Sync + 'static>(&self, value: T) {
        let leaked: StateEntry = Box::leak(Box::new(value));
        self.inner
            .states
            .lock()
            .unwrap()
            .insert(TypeId::of::<T>(), leaked);
    }

    pub fn state<T: Send + Sync + 'static>(&self) -> State<'static, T> {
        self.try_state::<T>()
            .unwrap_or_else(|| panic!("state {} is not managed", std::any::type_name::<T>()))
    }

    pub fn try_state<T: Send + Sync + 'static>(&self) -> Option<State<'static, T>> {
        let map = self.inner.states.lock().ok()?;
        let entry = *map.get(&TypeId::of::<T>())?;
        let value = entry.downcast_ref::<T>()?;
        Some(State { value })
    }

    pub fn path(&self) -> PathResolver {
        PathResolver
    }

    pub fn package_info(&self) -> PackageInfo {
        PackageInfo {
            version: env!("CARGO_PKG_VERSION").to_string(),
        }
    }

    /// The old WebView frontend listened to these events; the Go panel uses
    /// the IPC messages instead. Kept so clipboard code can stay unchanged.
    pub fn emit<S: serde::Serialize + Clone>(
        &self,
        _event: &str,
        _payload: S,
    ) -> Result<(), String> {
        Ok(())
    }

    pub fn exit(&self, _code: i32) {
        crate::global_state::EXIT_REQUESTED.store(true, Ordering::Relaxed);
        if IN_PROCESS_HOST.load(Ordering::Relaxed) {
            return;
        }
        #[cfg(windows)]
        if let Some(thread) = MAIN_THREAD_ID.get() {
            unsafe {
                let _ = PostThreadMessageW(*thread, WM_QUIT, WPARAM(0), LPARAM(0));
            }
        }
    }

    pub fn global_shortcut(&self) -> shortcut::GlobalShortcutManager {
        shortcut::GlobalShortcutManager
    }
}

impl App {
    pub fn new() -> Self {
        Self {
            handle: AppHandle {
                inner: Arc::new(Runtime {
                    states: Mutex::new(std::collections::HashMap::new()),
                }),
            },
        }
    }

    pub fn handle(&self) -> &AppHandle {
        &self.handle
    }

    pub fn manage<T: Send + Sync + 'static>(&self, value: T) {
        self.handle.manage(value);
    }

    pub fn state<T: Send + Sync + 'static>(&self) -> State<'static, T> {
        self.handle.state::<T>()
    }

    pub fn try_state<T: Send + Sync + 'static>(&self) -> Option<State<'static, T>> {
        self.handle.try_state::<T>()
    }

    pub fn path(&self) -> PathResolver {
        self.handle.path()
    }

    pub fn package_info(&self) -> PackageInfo {
        self.handle.package_info()
    }

    pub fn exit(&self, code: i32) {
        self.handle.exit(code);
    }

    pub fn global_shortcut(&self) -> shortcut::GlobalShortcutManager {
        self.handle.global_shortcut()
    }
}

pub fn init() {
    #[cfg(windows)]
    unsafe {
        // Create this thread's message queue before anything can post to it.
        let mut msg = MSG::default();
        let _ = PeekMessageW(&mut msg, None, 0, 0, PM_NOREMOVE);
        let _ = MAIN_THREAD_ID.set(GetCurrentThreadId());
    }
    let _ = runtime();
    shortcut::init();
}

/// Mark this runtime as a DLL loaded by the Go/mygo host.
///
/// In this mode the host owns the process lifetime, so `AppHandle::exit` must
/// not post `WM_QUIT` into the host's main-thread message loop.
pub fn set_in_process_host() {
    IN_PROCESS_HOST.store(true, Ordering::Relaxed);
}

pub fn in_process_host() -> bool {
    IN_PROCESS_HOST.load(Ordering::Relaxed)
}

pub fn run_message_loop() {
    #[cfg(windows)]
    unsafe {
        let mut msg = MSG::default();
        while GetMessageW(&mut msg, None, 0, 0).as_bool() {
            let _ = TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }
    }
}

fn runtime() -> &'static tokio::runtime::Runtime {
    ASYNC_RUNTIME.get_or_init(|| {
        tokio::runtime::Builder::new_multi_thread()
            .worker_threads(2)
            .enable_all()
            .build()
            .expect("build async runtime")
    })
}

pub fn spawn<F>(future: F) -> tokio::task::JoinHandle<F::Output>
where
    F: Future + Send + 'static,
    F::Output: Send + 'static,
{
    runtime().spawn(future)
}

pub fn spawn_blocking<F, R>(f: F) -> tokio::task::JoinHandle<R>
where
    F: FnOnce() -> R + Send + 'static,
    R: Send + 'static,
{
    runtime().spawn_blocking(f)
}

/// Raw shutdown flag used by the message-only paths (tests / non-Windows).
#[allow(dead_code)]
pub static RUNTIME_STARTED: AtomicBool = AtomicBool::new(false);

pub fn pick_folder() -> Option<PathBuf> {
    #[cfg(windows)]
    {
        rfd::FileDialog::new().pick_folder()
    }
    #[cfg(not(windows))]
    {
        None
    }
}
