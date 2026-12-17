//! Global shortcuts without tauri-plugin-global-shortcut.
//!
//! Registration happens on a dedicated thread with a Win32 message queue, and
//! WM_HOTKEY is dispatched to the same handler the engine used before.

use std::collections::HashMap;
use std::fmt;
use std::str::FromStr;
use std::sync::atomic::{AtomicI32, Ordering};
use std::sync::mpsc::{self, SyncSender};
use std::sync::{Mutex, OnceLock};
use std::time::Duration;

use super::AppHandle;

#[cfg(windows)]
use windows::Win32::Foundation::{LPARAM, WPARAM};
#[cfg(windows)]
use windows::Win32::System::Threading::GetCurrentThreadId;
#[cfg(windows)]
use windows::Win32::UI::Input::KeyboardAndMouse::{
    RegisterHotKey, UnregisterHotKey, MOD_ALT, MOD_CONTROL, MOD_NOREPEAT, MOD_SHIFT, MOD_WIN,
};
#[cfg(windows)]
use windows::Win32::UI::WindowsAndMessaging::{
    DispatchMessageW, GetMessageW, PeekMessageW, PostThreadMessageW, TranslateMessage, MSG,
    PM_NOREMOVE, WM_HOTKEY,
};

const WM_APP_HOTKEY_CMD: u32 = 0x8000 + 0x52;

type HotkeyHandler = fn(&AppHandle, &Shortcut);

static HOTKEY_HANDLER: OnceLock<HotkeyHandler> = OnceLock::new();

/// Registers the engine-side handler for global hotkey presses. Kept as a
/// callback so the runtime crate does not depend on the application layer.
pub fn set_handler(handler: HotkeyHandler) {
    let _ = HOTKEY_HANDLER.set(handler);
}

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Shortcut {
    modifiers: u32,
    vk: u32,
}

#[derive(Debug)]
pub struct HotkeyError(String);

impl fmt::Display for HotkeyError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.0)
    }
}

impl std::error::Error for HotkeyError {}

impl FromStr for Shortcut {
    type Err = HotkeyError;

    fn from_str(value: &str) -> Result<Self, Self::Err> {
        let mut modifiers = 0u32;
        let mut vk = None;
        for raw in value.split('+') {
            let part = raw.trim();
            if part.is_empty() {
                continue;
            }
            match part.to_ascii_uppercase().as_str() {
                "CTRL" | "CONTROL" => modifiers |= MOD_CONTROL.0,
                "SHIFT" => modifiers |= MOD_SHIFT.0,
                "ALT" | "OPTION" => modifiers |= MOD_ALT.0,
                "SUPER" | "WIN" | "COMMAND" | "CMD" | "META" => modifiers |= MOD_WIN.0,
                _ => {
                    vk = key_code(part);
                    if vk.is_none() {
                        return Err(HotkeyError(format!("unknown key: {part}")));
                    }
                }
            }
        }
        let vk = vk.ok_or_else(|| HotkeyError(format!("shortcut has no key: {value}")))?;
        Ok(Self { modifiers, vk })
    }
}

fn key_code(key: &str) -> Option<u32> {
    let upper = key.to_ascii_uppercase();
    if upper.chars().count() == 1 {
        let c = upper.chars().next()?;
        if c.is_ascii_alphanumeric() {
            return Some(c as u32);
        }
    }
    if let Some(n) = upper.strip_prefix('F').and_then(|s| s.parse::<u32>().ok()) {
        if (1..=24).contains(&n) {
            return Some(0x6F + n);
        }
    }
    Some(match upper.as_str() {
        "SPACE" => 0x20,
        "ENTER" | "RETURN" => 0x0D,
        "TAB" => 0x09,
        "ESC" | "ESCAPE" => 0x1B,
        "BACKSPACE" => 0x08,
        "DELETE" | "DEL" => 0x2E,
        "INSERT" | "INS" => 0x2D,
        "HOME" => 0x24,
        "END" => 0x23,
        "PAGEUP" | "PRIOR" => 0x21,
        "PAGEDOWN" | "NEXT" => 0x22,
        "UP" => 0x26,
        "DOWN" => 0x28,
        "LEFT" => 0x25,
        "RIGHT" => 0x27,
        "MINUS" | "-" => 0xBD,
        "PLUS" | "=" => 0xBB,
        "COMMA" | "," => 0xBC,
        "PERIOD" | "." => 0xBE,
        "SLASH" | "/" => 0xBF,
        "SEMICOLON" | ";" => 0xBA,
        "QUOTE" | "'" => 0xDE,
        "LBRACKET" | "[" => 0xDB,
        "RBRACKET" | "]" => 0xDD,
        "BACKSLASH" | "\\" => 0xDC,
        "TILDE" | "`" => 0xC0,
        _ => return None,
    })
}

struct Registrar {
    thread_id: u32,
    commands: Mutex<Vec<(Command, SyncSender<Result<(), String>>)>>,
}

enum Command {
    Register(Shortcut, AppHandle),
    Unregister(Shortcut),
    UnregisterAll,
}

static REGISTRAR: OnceLock<Registrar> = OnceLock::new();
static NEXT_ID: AtomicI32 = AtomicI32::new(1);

pub fn init() {
    let _ = REGISTRAR.get_or_init(|| {
        let (ready_tx, ready_rx) = mpsc::channel();
        std::thread::Builder::new()
            .name("global-hotkeys".to_string())
            .spawn(move || hotkey_thread(ready_tx))
            .expect("spawn hotkey thread");
        let thread_id = ready_rx.recv_timeout(Duration::from_secs(2)).unwrap_or(0);
        Registrar {
            thread_id,
            commands: Mutex::new(Vec::new()),
        }
    });
}

fn post_command() {
    if let Some(registrar) = REGISTRAR.get() {
        if registrar.thread_id != 0 {
            #[cfg(windows)]
            unsafe {
                let _ = PostThreadMessageW(
                    registrar.thread_id,
                    WM_APP_HOTKEY_CMD,
                    WPARAM(0),
                    LPARAM(0),
                );
            }
        }
    }
}

pub fn register(shortcut: Shortcut, app: AppHandle) -> Result<(), HotkeyError> {
    execute(Command::Register(shortcut, app)).map_err(HotkeyError)
}

pub fn unregister(shortcut: Shortcut) -> Result<(), HotkeyError> {
    execute(Command::Unregister(shortcut)).map_err(HotkeyError)
}

pub fn unregister_all() -> Result<(), HotkeyError> {
    execute(Command::UnregisterAll).map_err(HotkeyError)
}

fn execute(command: Command) -> Result<(), String> {
    let registrar = REGISTRAR
        .get()
        .ok_or_else(|| "hotkey thread is not running".to_string())?;
    let (tx, rx) = mpsc::sync_channel(1);
    registrar
        .commands
        .lock()
        .map_err(|_| "hotkey command queue poisoned".to_string())?
        .push((command, tx));
    post_command();
    rx.recv_timeout(Duration::from_secs(2))
        .map_err(|_| "hotkey thread did not answer".to_string())?
}

fn hotkey_thread(ready: mpsc::Sender<u32>) {
    #[cfg(windows)]
    unsafe {
        let mut msg = MSG::default();
        let _ = PeekMessageW(&mut msg, None, 0, 0, PM_NOREMOVE);
        let thread_id = GetCurrentThreadId();
        let _ = ready.send(thread_id);
        let mut registered: HashMap<i32, Shortcut> = HashMap::new();

        while GetMessageW(&mut msg, None, 0, 0).as_bool() {
            if msg.message == WM_APP_HOTKEY_CMD {
                drain_commands(&mut registered);
            } else if msg.message == WM_HOTKEY {
                let id = msg.wParam.0 as i32;
                if let Some(shortcut) = registered.get(&id) {
                    let shortcut = shortcut.clone();
                    if let Some(app) = crate::global_state::GLOBAL_APP_HANDLE.get() {
                        if let Some(handler) = HOTKEY_HANDLER.get() {
                            handler(app, &shortcut);
                        }
                    }
                }
            }
            let _ = TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }
    }
    #[cfg(not(windows))]
    {
        let _ = ready.send(0);
    }
}

#[cfg(windows)]
fn drain_commands(registered: &mut HashMap<i32, Shortcut>) {
    let Some(registrar) = REGISTRAR.get() else {
        return;
    };
    let commands = match registrar.commands.lock() {
        Ok(mut queue) => std::mem::take(&mut *queue),
        Err(_) => return,
    };
    for (command, reply) in commands {
        let result = match command {
            Command::Register(shortcut, app) => {
                let id = NEXT_ID.fetch_add(1, Ordering::Relaxed);
                unsafe {
                    RegisterHotKey(
                        None,
                        id,
                        windows::Win32::UI::Input::KeyboardAndMouse::HOT_KEY_MODIFIERS(
                            shortcut.modifiers | MOD_NOREPEAT.0,
                        ),
                        shortcut.vk,
                    )
                }
                .map(|_| {
                    registered.insert(id, shortcut);
                    let _ = &app;
                })
                .map_err(|e| e.to_string())
            }
            Command::Unregister(shortcut) => {
                if let Some((&id, _)) = registered.iter().find(|(_, s)| **s == shortcut) {
                    let result = unsafe { UnregisterHotKey(None, id) };
                    registered.remove(&id);
                    result.map_err(|e| e.to_string())
                } else {
                    Ok(())
                }
            }
            Command::UnregisterAll => {
                let mut first_err = None;
                for id in registered.keys() {
                    if let Err(e) = unsafe { UnregisterHotKey(None, *id) } {
                        first_err.get_or_insert(e.to_string());
                    }
                }
                registered.clear();
                match first_err {
                    Some(e) => Err(e),
                    None => Ok(()),
                }
            }
        };
        let _ = reply.send(result);
    }
}

pub struct GlobalShortcutManager;

impl GlobalShortcutManager {
    pub fn register(&self, shortcut: Shortcut) -> Result<(), HotkeyError> {
        let app = crate::global_state::GLOBAL_APP_HANDLE
            .get()
            .cloned()
            .ok_or_else(|| HotkeyError("app handle is not ready".to_string()))?;
        register(shortcut, app)
    }

    pub fn unregister(&self, shortcut: Shortcut) -> Result<(), HotkeyError> {
        unregister(shortcut)
    }

    pub fn unregister_all(&self) -> Result<(), HotkeyError> {
        unregister_all()
    }
}

pub trait GlobalShortcutExt {
    fn global_shortcut(&self) -> GlobalShortcutManager;
}

impl GlobalShortcutExt for AppHandle {
    fn global_shortcut(&self) -> GlobalShortcutManager {
        GlobalShortcutManager
    }
}
