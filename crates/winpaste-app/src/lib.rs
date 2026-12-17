//! In-process WinPaste engine.
//!
//! The installed application loads this crate as `winpaste-engine.dll` into
//! the Go/mygo host. The standalone `winpaste-app` binary remains available
//! for development and diagnostics.

#[cfg(feature = "dhat-heap")]
#[global_allocator]
static ALLOC: dhat::Alloc = dhat::Alloc;

pub mod app;
pub mod services;

use crate::app::setup;
use std::sync::atomic::{AtomicBool, Ordering};
use winpaste_core::error;
use winpaste_core::global_state::*;
use winpaste_core::info;
use winpaste_core::runtime;

static ENGINE_STARTED: AtomicBool = AtomicBool::new(false);
static ENGINE_STOPPED: AtomicBool = AtomicBool::new(false);

/// Stage trace for the engine: a startup that dies before the file logger
/// exists would otherwise be invisible. Debug builds always write it; release
/// builds opt in with WINPASTE_BOOT_TRACE=1.
pub fn boot_trace(stage: &str) {
    if !cfg!(debug_assertions) && std::env::var_os("WINPASTE_BOOT_TRACE").is_none() {
        return;
    }
    use std::io::Write;
    let path = std::env::temp_dir().join("winpaste-boot.log");
    if let Ok(mut f) = std::fs::OpenOptions::new()
        .create(true)
        .append(true)
        .open(path)
    {
        let _ = writeln!(f, "{:?} {}", std::time::SystemTime::now(), stage);
    }
}

fn shutdown_hooks() {
    #[cfg(windows)]
    unsafe {
        let h_hook = HOOK_HANDLE.swap(std::ptr::null_mut(), Ordering::SeqCst);
        if !h_hook.is_null() {
            let _ = windows::Win32::UI::WindowsAndMessaging::UnhookWindowsHookEx(
                windows::Win32::UI::WindowsAndMessaging::HHOOK(h_hook as _),
            );
        }
        let h_mouse = HOOK_MOUSE_HANDLE.swap(std::ptr::null_mut(), Ordering::SeqCst);
        if !h_mouse.is_null() {
            let _ = windows::Win32::UI::WindowsAndMessaging::UnhookWindowsHookEx(
                windows::Win32::UI::WindowsAndMessaging::HHOOK(h_mouse as _),
            );
        }
    }
}

/// Standalone binary entry point.
pub fn run_cli() {
    #[cfg(feature = "dhat-heap")]
    let _profiler = dhat::Profiler::new_heap();

    boot_trace("main: start");
    let _ = dotenvy::dotenv();
    runtime::init();
    boot_trace("main: runtime ready");

    let app = runtime::App::new();
    boot_trace("main: app created");
    if let Err(e) = setup::init(&app) {
        boot_trace("main: setup failed");
        error!(">>> [STARTUP] setup failed: {}", e);
    } else {
        boot_trace("main: setup ok");
        info!(">>> [STARTUP] engine ready");
        runtime::run_message_loop();
        boot_trace("main: loop exited");
    }

    shutdown_hooks();
}

/// Start the engine inside the Go/mygo host process.
///
/// Returns 0 on success. The call is non-blocking: Win32 hooks, global
/// shortcuts, Tokio services and the loopback IPC server all use their own
/// threads, so the Go main loop remains the process UI loop.
#[unsafe(no_mangle)]
pub extern "C" fn winpaste_engine_start() -> i32 {
    if ENGINE_STARTED.swap(true, Ordering::SeqCst) {
        return 0;
    }

    boot_trace("dll: start");
    let _ = dotenvy::dotenv();
    runtime::set_in_process_host();
    runtime::init();
    boot_trace("dll: runtime ready");

    let app = runtime::App::new();
    boot_trace("dll: app created");
    match setup::init(&app) {
        Ok(()) => {
            boot_trace("dll: setup ok");
            info!(">>> [STARTUP] engine ready (in-process)");
            0
        }
        Err(e) => {
            boot_trace("dll: setup failed");
            error!(">>> [STARTUP] in-process setup failed: {}", e);
            1
        }
    }
}

/// Stop engine-owned hooks and shortcuts before the host exits.
///
/// The DLL must stay loaded for the rest of the process lifetime because the
/// engine's background threads cannot be safely torn down by `FreeLibrary`.
#[unsafe(no_mangle)]
pub extern "C" fn winpaste_engine_stop() {
    if ENGINE_STOPPED.swap(true, Ordering::SeqCst) {
        return;
    }
    #[cfg(feature = "clipboard")]
    if let Some(app) = winpaste_core::global_state::GLOBAL_APP_HANDLE.get() {
        if let Some(queue) = app.try_state::<winpaste_core::app_state::EncryptionQueueState>() {
            let _ = queue.0.flush();
        }
    }
    EXIT_REQUESTED.store(true, Ordering::Relaxed);
    let _ = runtime::shortcut::unregister_all();
    shutdown_hooks();
}
