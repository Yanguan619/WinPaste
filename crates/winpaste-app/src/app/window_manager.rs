//! Engine-side panel entry points.
//!
//! The panel itself is the Go/mygo process in `ui/`. This module keeps only the
//! toggles the tray, the hotkey and the hook worker call; all window creation,
//! positioning and recovery live in that process now.

use std::sync::atomic::Ordering;

use winpaste_core::runtime::AppHandle;

#[cfg(windows)]
use windows::Win32::Foundation::HWND;
use winpaste_core::app_state::SettingsState;
use winpaste_infra::database::DbState;
use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;
#[cfg(windows)]
use winpaste_infra::infrastructure::windows_ext::WindowExt;

/// Toggle the panel (Win+V, tray left click).
pub fn toggle_window(app: &AppHandle) {
    crate::services::ipc::toggle(app);
}

/// Tray menu / second launch: show the panel, never hide it.
pub fn show_window_from_external(app: &AppHandle) {
    crate::services::ipc::show(app);
}

/// Whether lightweight (record-only) mode is active.
pub fn is_lightweight(app: &AppHandle) -> bool {
    app.try_state::<SettingsState>()
        .map(|s| s.lightweight_mode.load(Ordering::Relaxed))
        .unwrap_or(false)
}

/// Core lightweight-mode toggle shared by the tray handler and the settings UI.
pub fn apply_lightweight_mode(app: &AppHandle, enabled: bool) -> Result<(), String> {
    app.state::<SettingsState>()
        .lightweight_mode
        .store(enabled, Ordering::Relaxed);
    if let Some(db) = app.try_state::<DbState>() {
        let _ = db
            .settings_repo
            .set("app.lightweight_mode", &enabled.to_string());
    }
    if enabled {
        crate::services::ipc::hide();
    }
    Ok(())
}

/// Hand focus back to the window the user was in before the panel opened.
pub fn restore_last_focus(_app_handle: AppHandle) -> Result<(), String> {
    #[cfg(windows)]
    {
        let last_hwnd_val = crate::LAST_ACTIVE_HWND.load(Ordering::Relaxed);
        if last_hwnd_val == 0 {
            return Ok(());
        }
        WindowExt::force_focus_window(HWND(last_hwnd_val as _));
        std::thread::sleep(std::time::Duration::from_millis(60));
    }
    Ok(())
}

pub fn release_win_keys() {
    #[cfg(target_os = "windows")]
    WindowExt::release_win_keys();
}
