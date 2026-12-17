use crate::app::hooks::is_win_v_hotkey;
use std::sync::atomic::Ordering;
use winpaste_core::app_state::SettingsState;
use winpaste_core::error::{AppError, AppResult};
use winpaste_core::runtime::{AppHandle, State};
use winpaste_infra::database::DbState;
use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;

pub fn set_sequential_mode(
    app_handle: AppHandle,
    state: State<'_, winpaste_core::app_state::SettingsState>,
    enabled: bool,
) {
    state.sequential_mode.store(enabled, Ordering::Relaxed);
    let db_state = app_handle.state::<DbState>();
    let _ = db_state
        .settings_repo
        .set("app.sequential_mode", &enabled.to_string());

    use winpaste_core::runtime::shortcut::Shortcut;
    let seq_hotkey = state.sequential_paste_hotkey.lock().unwrap().clone();
    if !seq_hotkey.is_empty() {
        let normalized = seq_hotkey.replace("Win", "Super");
        if let Ok(shortcut) = normalized.parse::<Shortcut>() {
            if enabled {
                let _ = app_handle.global_shortcut().register(shortcut);
            } else {
                let _ = app_handle.global_shortcut().unregister(shortcut);
            }
        }
    }
}

pub fn set_sequential_hotkey(
    app_handle: AppHandle,
    state: State<'_, SettingsState>,
    hotkey: String,
) -> AppResult<()> {
    if let Ok(mut guard) = state.sequential_paste_hotkey.lock() {
        *guard = hotkey.clone();
    }

    let db_state = app_handle.state::<DbState>();
    db_state
        .settings_repo
        .set("app.sequential_hotkey", &hotkey)
        .map_err(AppError::from)?;
    reapply_hotkeys(&app_handle, &state);
    Ok(())
}

pub fn set_rich_paste_hotkey(
    app_handle: AppHandle,
    state: State<'_, SettingsState>,
    hotkey: String,
) -> AppResult<()> {
    if let Ok(mut guard) = state.rich_paste_hotkey.lock() {
        *guard = hotkey.clone();
    }

    let db_state = app_handle.state::<DbState>();
    db_state
        .settings_repo
        .set("app.rich_paste_hotkey", &hotkey)
        .map_err(AppError::from)?;
    reapply_hotkeys(&app_handle, &state);
    Ok(())
}

pub fn set_search_hotkey(
    app_handle: AppHandle,
    state: State<'_, SettingsState>,
    hotkey: String,
) -> AppResult<()> {
    if let Ok(mut guard) = state.search_hotkey.lock() {
        *guard = hotkey.clone();
    }

    let db_state = app_handle.state::<DbState>();
    db_state
        .settings_repo
        .set("app.search_hotkey", &hotkey)
        .map_err(AppError::from)?;
    reapply_hotkeys(&app_handle, &state);
    Ok(())
}

/// 任一热键变更后都走 `register_hotkey`：它先注销全部再按内存值重注册
/// 主热键与所有副热键，避免每个 setter 各复制一份注册顺序。
fn reapply_hotkeys(app_handle: &AppHandle, state: &SettingsState) {
    let main = state
        .main_hotkey
        .lock()
        .map(|v| v.clone())
        .unwrap_or_default();
    if let Err(e) = super::hotkey_cmd::register_hotkey(app_handle.clone(), main) {
        winpaste_core::error!(">>> re-register hotkeys failed: {}", e);
    }
}

pub fn set_deduplication(
    app_handle: AppHandle,
    state: State<'_, winpaste_core::app_state::SettingsState>,
    enabled: bool,
) {
    state.deduplicate.store(enabled, Ordering::Relaxed);
    let db_state = app_handle.state::<DbState>();
    let _ = db_state
        .settings_repo
        .set("app.deduplicate", &enabled.to_string());
}

pub fn save_setting(
    db_state: State<'_, DbState>,
    settings_state: State<'_, winpaste_core::app_state::SettingsState>,
    key: String,
    value: String,
) -> AppResult<()> {
    match key.as_str() {
        "app.arrow_key_selection" => {
            settings_state
                .arrow_key_selection
                .store(value == "true", Ordering::Relaxed);
        }
        "app.sequential_mode" => {
            settings_state
                .sequential_mode
                .store(value == "true", Ordering::Relaxed);
        }
        "app.quick_paste_enabled" => {
            settings_state
                .quick_paste_enabled
                .store(value == "true", Ordering::Relaxed);
        }
        "app.sound_enabled" => {
            settings_state
                .sound_enabled
                .store(value == "true", Ordering::Relaxed);
        }
        "app.persistent" => {
            settings_state
                .persistent
                .store(value != "false", Ordering::Relaxed);
        }
        "app.capture_files" => {
            settings_state
                .capture_files
                .store(value != "false", Ordering::Relaxed);
        }
        "app.capture_rich_text" => {
            settings_state
                .capture_rich_text
                .store(value == "true", Ordering::Relaxed);
        }
        "app.silent_start" => {
            settings_state
                .silent_start
                .store(value != "false", Ordering::Relaxed);
        }
        "app.delete_after_paste" => {
            settings_state
                .delete_after_paste
                .store(value == "true", Ordering::Relaxed);
        }
        "app.privacy_protection" => {
            settings_state
                .privacy_protection
                .store(value == "true", Ordering::Relaxed);
        }
        "app.edge_docking" => {
            settings_state
                .edge_docking
                .store(value == "true", Ordering::Relaxed);
        }
        "app.follow_mouse" => {
            settings_state
                .follow_mouse
                .store(value != "false", Ordering::Relaxed);
        }
        "app.follow_caret" => {
            settings_state
                .follow_caret
                .store(value == "true", Ordering::Relaxed);
        }
        "app.hide_tray_icon" => {
            settings_state
                .hide_tray_icon
                .store(value == "true", Ordering::Relaxed);
        }
        "app.paste_method" => {
            if let Ok(mut guard) = settings_state.paste_method.lock() {
                *guard = value.clone();
            }
        }
        "app.color_mode" => {
            if let Ok(mut guard) = settings_state.color_mode.lock() {
                *guard = value.clone();
            }
        }
        "app.screenshot_hotkey" => {
            if let Ok(mut guard) = settings_state.screenshot_hotkey.lock() {
                *guard = value.clone();
            }
        }
        "app.record_hotkey" => {
            if let Ok(mut guard) = settings_state.record_hotkey.lock() {
                *guard = value.clone();
            }
        }
        "app.ocr_hotkey" => {
            if let Ok(mut guard) = settings_state.ocr_hotkey.lock() {
                *guard = value.clone();
            }
        }
        "app.rich_paste_hotkey" => {
            if let Ok(mut guard) = settings_state.rich_paste_hotkey.lock() {
                *guard = value.clone();
            }
        }
        "app.search_hotkey" => {
            if let Ok(mut guard) = settings_state.search_hotkey.lock() {
                *guard = value.clone();
            }
        }
        "app.sequential_hotkey" => {
            if let Ok(mut guard) = settings_state.sequential_paste_hotkey.lock() {
                *guard = value.clone();
            }
        }
        _ => {}
    }

    db_state
        .settings_repo
        .set(&key, &value)
        .map_err(AppError::from)
}

pub fn get_settings(
    state: State<'_, DbState>,
) -> AppResult<std::collections::HashMap<String, String>> {
    state.settings_repo.get_all().map_err(AppError::from)
}

pub fn set_arrow_key_selection(
    state: State<'_, winpaste_core::app_state::SettingsState>,
    enabled: bool,
) -> AppResult<()> {
    state.arrow_key_selection.store(enabled, Ordering::Relaxed);
    Ok(())
}

pub fn set_persistence(
    state: State<'_, winpaste_core::app_state::SettingsState>,
    db_state: State<'_, DbState>,
    enabled: bool,
) -> AppResult<()> {
    state.persistent.store(enabled, Ordering::Relaxed);
    db_state
        .settings_repo
        .set("app.persistent", &enabled.to_string())
        .map_err(AppError::from)
}

pub fn set_capture_files(
    state: State<'_, winpaste_core::app_state::SettingsState>,
    db_state: State<'_, DbState>,
    enabled: bool,
) -> AppResult<()> {
    state.capture_files.store(enabled, Ordering::Relaxed);
    db_state
        .settings_repo
        .set("app.capture_files", &enabled.to_string())
        .map_err(AppError::from)
}

pub fn set_capture_rich_text(
    state: State<'_, winpaste_core::app_state::SettingsState>,
    db_state: State<'_, DbState>,
    enabled: bool,
) -> AppResult<()> {
    state.capture_rich_text.store(enabled, Ordering::Relaxed);
    db_state
        .settings_repo
        .set("app.capture_rich_text", &enabled.to_string())
        .map_err(AppError::from)
}

pub fn set_silent_start(
    state: State<'_, winpaste_core::app_state::SettingsState>,
    db_state: State<'_, DbState>,
    enabled: bool,
) -> AppResult<()> {
    state.silent_start.store(enabled, Ordering::Relaxed);
    db_state
        .settings_repo
        .set("app.silent_start", &enabled.to_string())
        .map_err(AppError::from)
}

pub fn set_delete_after_paste(
    state: State<'_, winpaste_core::app_state::SettingsState>,
    db_state: State<'_, DbState>,
    enabled: bool,
) -> AppResult<()> {
    state.delete_after_paste.store(enabled, Ordering::Relaxed);
    db_state
        .settings_repo
        .set("app.delete_after_paste", &enabled.to_string())
        .map_err(AppError::from)
}

pub fn set_privacy_protection(
    state: State<'_, winpaste_core::app_state::SettingsState>,
    db_state: State<'_, DbState>,
    enabled: bool,
) -> AppResult<()> {
    state.privacy_protection.store(enabled, Ordering::Relaxed);
    db_state
        .settings_repo
        .set("app.privacy_protection", &enabled.to_string())
        .map_err(AppError::from)
}

pub fn set_privacy_protection_kinds(
    state: State<'_, winpaste_core::app_state::SettingsState>,
    db_state: State<'_, DbState>,
    kinds: Vec<String>,
) -> AppResult<()> {
    let mut guard = state.privacy_protection_kinds.lock().unwrap();
    *guard = kinds.clone();
    let serialized = kinds.join(",");
    db_state
        .settings_repo
        .set("app.privacy_protection_kinds", &serialized)
        .map_err(AppError::from)
}

pub fn set_privacy_protection_custom_rules(
    state: State<'_, winpaste_core::app_state::SettingsState>,
    db_state: State<'_, DbState>,
    rules: String,
) -> AppResult<()> {
    let list = rules
        .lines()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .collect::<Vec<_>>();
    let mut guard = state.privacy_protection_custom_rules.lock().unwrap();
    *guard = list;
    db_state
        .settings_repo
        .set("app.privacy_protection_custom_rules", &rules)
        .map_err(AppError::from)
}

pub fn set_sound_enabled(
    state: State<'_, winpaste_core::app_state::SettingsState>,
    db_state: State<'_, DbState>,
    enabled: bool,
) -> AppResult<()> {
    state.sound_enabled.store(enabled, Ordering::Relaxed);
    db_state
        .settings_repo
        .set("app.sound_enabled", &enabled.to_string())
        .map_err(AppError::from)
}

pub fn reset_settings(
    app: AppHandle,
    state: State<'_, DbState>,
    settings_state: State<'_, winpaste_core::app_state::SettingsState>,
) -> AppResult<()> {
    use winpaste_core::runtime::shortcut::Shortcut;
    use winpaste_infra::database::seed_defaults;

    state.settings_repo.clear().map_err(AppError::from)?;
    {
        let conn = state.conn.lock().unwrap();
        seed_defaults(&conn).map_err(AppError::from)?;
    }

    let machine_id = crate::app::system::get_machine_id();
    let new_id = format!("{}-0000-0000-0000-000000000000", machine_id);
    state
        .settings_repo
        .set("app.anon_id", &new_id)
        .map_err(AppError::from)?;

    let main_hotkey = state
        .settings_repo
        .get("app.hotkey")
        .unwrap_or(Some("Alt+C".to_string()))
        .unwrap_or("Alt+C".to_string());
    let seq_hotkey = state
        .settings_repo
        .get("app.sequential_hotkey")
        .unwrap_or(Some("Alt+V".to_string()))
        .unwrap_or("Alt+V".to_string());
    let rich_hotkey = state
        .settings_repo
        .get("app.rich_paste_hotkey")
        .unwrap_or(Some("Ctrl+Shift+Z".to_string()))
        .unwrap_or("Ctrl+Shift+Z".to_string());
    let search_hotkey = state
        .settings_repo
        .get("app.search_hotkey")
        .unwrap_or(Some("".to_string()))
        .unwrap_or("".to_string());
    // reset 会 clear + seed_defaults，paste_method 会回到默认值；内存缓存必须同步，
    // 否则重启前（relaunch 失败时）粘贴方式仍用旧值。
    let paste_method = state
        .settings_repo
        .get("app.paste_method")
        .unwrap_or(Some("shift_insert".to_string()))
        .unwrap_or("shift_insert".to_string());
    {
        let mut guard = settings_state.paste_method.lock().unwrap();
        *guard = paste_method;
    }

    {
        let mut guard = settings_state.main_hotkey.lock().unwrap();
        *guard = main_hotkey.clone();
    }
    {
        let mut guard = settings_state.sequential_paste_hotkey.lock().unwrap();
        *guard = seq_hotkey.clone();
    }
    {
        let mut guard = settings_state.rich_paste_hotkey.lock().unwrap();
        *guard = rich_hotkey.clone();
    }
    {
        let mut guard = settings_state.search_hotkey.lock().unwrap();
        *guard = search_hotkey.clone();
    }
    {
        let mut guard = winpaste_core::global_state::HOTKEY_STRING.lock().unwrap();
        *guard = main_hotkey.clone();
    }

    let _ = app.global_shortcut().unregister_all();
    winpaste_core::global_state::WIN_V_VIA_HOTKEY.store(false, Ordering::SeqCst);
    // 重置后主快捷键回到 Alt+C：把系统 Win+V 还给 Explorer。
    let _ = crate::app::commands::system_cmd::sync_win_v_takeover(is_win_v_hotkey(&main_hotkey));

    if !main_hotkey.is_empty() && !is_win_v_hotkey(&main_hotkey) {
        if let Ok(shortcut) = main_hotkey.replace("Win", "Super").parse::<Shortcut>() {
            let _ = app.global_shortcut().register(shortcut);
        }
    }
    let seq_mode = settings_state.sequential_mode.load(Ordering::Relaxed);
    if seq_mode && !seq_hotkey.is_empty() {
        if let Ok(shortcut) = seq_hotkey.replace("Win", "Super").parse::<Shortcut>() {
            let _ = app.global_shortcut().register(shortcut);
        }
    }
    if !rich_hotkey.is_empty() {
        if let Ok(shortcut) = rich_hotkey.replace("Win", "Super").parse::<Shortcut>() {
            let _ = app.global_shortcut().register(shortcut);
        }
    }
    if !search_hotkey.is_empty() {
        if let Ok(shortcut) = search_hotkey.replace("Win", "Super").parse::<Shortcut>() {
            let _ = app.global_shortcut().register(shortcut);
        }
    }

    Ok(())
}

pub fn set_tray_visible(
    app_handle: AppHandle,
    state: State<'_, winpaste_core::app_state::SettingsState>,
    visible: bool,
) -> AppResult<()> {
    state.hide_tray_icon.store(!visible, Ordering::Relaxed);
    let db_state = app_handle.state::<DbState>();
    db_state
        .settings_repo
        .set("app.hide_tray_icon", &(!visible).to_string())
        .map_err(AppError::from)
}

pub fn set_edge_docking(
    app_handle: AppHandle,
    state: State<'_, winpaste_core::app_state::SettingsState>,
    enabled: bool,
) -> AppResult<()> {
    state.edge_docking.store(enabled, Ordering::Relaxed);
    let db_state = app_handle.state::<DbState>();
    db_state
        .settings_repo
        .set("app.edge_docking", &enabled.to_string())
        .map_err(AppError::from)
}

pub fn set_follow_mouse(
    app_handle: AppHandle,
    state: State<'_, winpaste_core::app_state::SettingsState>,
    enabled: bool,
) -> AppResult<()> {
    state.follow_mouse.store(enabled, Ordering::Relaxed);
    let db_state = app_handle.state::<DbState>();
    db_state
        .settings_repo
        .set("app.follow_mouse", &enabled.to_string())
        .map_err(AppError::from)
}

pub fn set_follow_caret(
    app_handle: AppHandle,
    state: State<'_, winpaste_core::app_state::SettingsState>,
    enabled: bool,
) -> AppResult<()> {
    state.follow_caret.store(enabled, Ordering::Relaxed);
    let db_state = app_handle.state::<DbState>();
    db_state
        .settings_repo
        .set("app.follow_caret", &enabled.to_string())
        .map_err(AppError::from)
}
