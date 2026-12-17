use rusqlite::{params, Connection, OptionalExtension};
use serde_json;
use std::sync::atomic::{AtomicBool, Ordering};
use winpaste_core::app_state::AppDataDir;
use winpaste_core::error::{AppError, AppResult};
use winpaste_core::global_state::EXIT_REQUESTED;
use winpaste_core::runtime::{AppHandle, State};
use winpaste_infra::database::ENCRYPT_PREFIX;

pub fn get_data_path(state: State<'_, AppDataDir>) -> AppResult<String> {
    let path = state.0.lock().unwrap();
    Ok(path.to_string_lossy().to_string())
}

pub fn open_folder(path: String) -> AppResult<()> {
    use std::process::Command;
    Command::new("explorer")
        .arg(path)
        .spawn()
        .map_err(|e| AppError::Internal(format!("Failed to open folder: {}", e)))?;
    Ok(())
}

pub fn open_data_folder(state: State<'_, AppDataDir>) -> AppResult<()> {
    let path = state.0.lock().unwrap();
    let path_str = path.to_string_lossy().to_string();

    use std::process::Command;
    Command::new("explorer")
        .arg(path_str)
        .spawn()
        .map_err(|e| AppError::Internal(format!("Failed to open data folder: {}", e)))?;
    Ok(())
}

pub fn open_file_with_default_app(file_path: String) -> AppResult<()> {
    use std::process::Command;
    Command::new("explorer")
        .arg(&file_path)
        .spawn()
        .map_err(|e| AppError::Internal(format!("Failed to open file: {}", e)))?;
    Ok(())
}

pub fn open_file_location(file_path: String) -> AppResult<()> {
    use std::process::Command;
    Command::new("explorer")
        .arg("/select,")
        .arg(&file_path)
        .spawn()
        .map_err(|e| AppError::Internal(format!("Failed to open file location: {}", e)))?;
    Ok(())
}

pub fn toggle_autostart(enabled: bool) -> AppResult<()> {
    use winreg::enums::*;
    use winreg::RegKey;

    if std::env::var_os("WINPASTE_DEV").is_some() {
        return Err(AppError::Validation(
            "开发模式不写入开机自启，请使用安装版".to_string(),
        ));
    }

    let hkcu = RegKey::predef(HKEY_CURRENT_USER);
    let key = hkcu
        .open_subkey_with_flags(
            "Software\\Microsoft\\Windows\\CurrentVersion\\Run",
            KEY_WRITE | KEY_READ,
        )
        .map_err(|e| AppError::Internal(e.to_string()))?;
    let app_path = autostart_exe()
        .map_err(|e| AppError::Internal(e.to_string()))?
        .to_string_lossy()
        .to_string();
    let cmd = format!("\"{}\" --minimized", app_path);

    if enabled {
        // 互斥：开启普通自启时尝试移除管理员自启任务（失败可忽略，
        // 正常情况下 UI 会阻止两个自启同时开启）
        let _ = remove_autostart_admin_task();
        key.set_value("winpaste", &cmd)
            .map_err(|e| AppError::Internal(e.to_string()))?;
    } else {
        let _ = key.delete_value("winpaste");
    }
    Ok(())
}

pub fn is_autostart_enabled() -> AppResult<bool> {
    use winreg::enums::*;
    use winreg::RegKey;
    let hkcu = RegKey::predef(HKEY_CURRENT_USER);
    let key = hkcu
        .open_subkey("Software\\Microsoft\\Windows\\CurrentVersion\\Run")
        .map_err(|e| AppError::Internal(e.to_string()))?;
    Ok(key.get_value::<String, _>("winpaste").is_ok())
}

// ============ 管理员权限开机自启动（任务计划程序） ============

const AUTOSTART_ADMIN_TASK_NAME: &str = "WinPaste";

fn run_schtasks_silent(args: &[&str]) -> std::io::Result<std::process::Output> {
    use std::os::windows::process::CommandExt;
    std::process::Command::new("schtasks")
        .args(args)
        .creation_flags(0x08000000) // CREATE_NO_WINDOW
        .output()
}

pub fn autostart_admin_task_exists() -> bool {
    match run_schtasks_silent(&["/Query", "/TN", AUTOSTART_ADMIN_TASK_NAME]) {
        Ok(output) => output.status.success(),
        Err(_) => false,
    }
}

fn remove_autostart_admin_task() -> std::io::Result<()> {
    if !autostart_admin_task_exists() {
        return Ok(());
    }
    run_schtasks_silent(&["/Delete", "/TN", AUTOSTART_ADMIN_TASK_NAME, "/F"]).map(|_| ())
}

/// 开启/关闭"以管理员权限开机自启动"（任务计划程序，登录时触发 + 最高权限）。
/// 开启时需要管理员权限（创建 HIGHEST 任务需提权）；开启后每次开机静默提权启动，
/// 不会再弹 UAC。
pub fn set_autostart_admin(enabled: bool) -> AppResult<()> {
    if std::env::var_os("WINPASTE_DEV").is_some() {
        return Err(AppError::Validation(
            "开发模式不写入开机自启，请使用安装版".to_string(),
        ));
    }

    let exe_path = autostart_exe()
        .map_err(|e| AppError::Internal(e.to_string()))?
        .to_string_lossy()
        .to_string();

    if enabled {
        // 互斥：关闭普通 HKCU Run 自启，避免开机双重启动
        {
            use winreg::enums::*;
            use winreg::RegKey;
            let hkcu = RegKey::predef(HKEY_CURRENT_USER);
            if let Ok(key) = hkcu.open_subkey_with_flags(
                "Software\\Microsoft\\Windows\\CurrentVersion\\Run",
                KEY_WRITE | KEY_READ,
            ) {
                let _ = key.delete_value("winpaste");
            }
        }

        let task_run = format!("\"{}\" --minimized", exe_path);
        let output = run_schtasks_silent(&[
            "/Create",
            "/TN",
            AUTOSTART_ADMIN_TASK_NAME,
            "/TR",
            &task_run,
            "/SC",
            "ONLOGON",
            "/RL",
            "HIGHEST",
            "/F",
        ])
        .map_err(|e| AppError::Internal(format!("执行 schtasks 失败: {}", e)))?;

        if !output.status.success() || !autostart_admin_task_exists() {
            let err = String::from_utf8_lossy(&output.stderr);
            if err.contains("拒绝访问")
                || err.contains("Access is denied")
                || err.contains("0x80070005")
            {
                return Err(AppError::Validation(
                    "需要管理员权限才能开启管理员开机自启动".to_string(),
                ));
            }
            return Err(AppError::Internal(format!(
                "schtasks create failed: {} {}",
                err,
                String::from_utf8_lossy(&output.stdout)
            )));
        }
    } else {
        let _ = remove_autostart_admin_task();
        if autostart_admin_task_exists() {
            return Err(AppError::Validation(
                "删除开机自启任务失败：需要管理员权限。请以管理员身份重启应用后再关闭".to_string(),
            ));
        }
    }
    Ok(())
}

/// 开机自启要拉起的是 Go 宿主（托盘/单实例都在那里），不是托管的 Rust 引擎。
fn autostart_exe() -> std::io::Result<std::path::PathBuf> {
    match std::env::var("WINPASTE_HOST_EXE") {
        Ok(p) if !p.is_empty() => Ok(std::path::PathBuf::from(p)),
        _ => std::env::current_exe(),
    }
}

pub fn is_autostart_admin_enabled() -> bool {
    autostart_admin_task_exists()
}

/// 读取安装程序语言选择（NSIS MUI_LANGDLL 写入 HKCU）。
/// 返回应用 locale：zh / tw / en；未安装或未选择时返回 None。
pub fn get_installer_language() -> AppResult<Option<String>> {
    use winreg::enums::*;
    use winreg::RegKey;

    // NSIS 模板：MANUKEY = Software\<manufacturer>，MANUPRODUCTKEY = <MANUKEY>\<productName>
    // manufacturer 未配置时取 identifier 第二段（com.winpaste.app -> winpaste）
    const MANUPRODUCTKEY: &str = "Software\\winpaste\\WinPaste";

    let hkcu = RegKey::predef(HKEY_CURRENT_USER);
    let Ok(key) = hkcu.open_subkey(MANUPRODUCTKEY) else {
        return Ok(None);
    };
    let Ok(raw) = key.get_value::<String, _>("Installer Language") else {
        return Ok(None);
    };
    let langid: u32 = match raw.trim().parse() {
        Ok(v) => v,
        Err(_) => return Ok(None),
    };

    Ok(match langid {
        2052 => Some("zh".to_string()),                      // 简体中文
        1028 | 3076 | 5124 | 4100 => Some("tw".to_string()), // 繁体中文
        1033 => Some("en".to_string()),                      // 英语
        _ => None,
    })
}

pub fn set_windows_clipboard_history(enabled: bool) -> AppResult<()> {
    use winreg::enums::*;
    use winreg::RegKey;
    let hkcu = RegKey::predef(HKEY_CURRENT_USER);
    let mut needs_restart = false;

    if let Ok((key, _)) = hkcu.create_subkey("Software\\Microsoft\\Clipboard") {
        let value: u32 = if enabled { 1 } else { 0 };
        let _ = key.set_value("EnableClipboardHistory", &value);
        let _ = key.set_value("EnableCloudClipboard", &value);
    }

    if let Ok((adv_key, _)) =
        hkcu.create_subkey("Software\\Microsoft\\Windows\\CurrentVersion\\Explorer\\Advanced")
    {
        let current_disabled: String = adv_key.get_value("DisabledHotkeys").unwrap_or_default();
        if current_disabled.to_uppercase().contains('V') {
            let new_val = current_disabled.to_uppercase().replace('V', "");
            if new_val.is_empty() {
                let _ = adv_key.delete_value("DisabledHotkeys");
            } else {
                let _ = adv_key.set_value("DisabledHotkeys", &new_val);
            }
            needs_restart = true;
        }
    }

    if let Ok((policy_key, _)) =
        hkcu.create_subkey("Software\\Microsoft\\Windows\\CurrentVersion\\Policies\\Explorer")
    {
        if policy_key
            .get_value::<u32, _>("DisallowClipboardHistory")
            .unwrap_or(0)
            != 0
        {
            let _ = policy_key.delete_value("DisallowClipboardHistory");
            needs_restart = true;
        }
    }

    // Policy-based clipboard lock can also exist under Software\Policies\Microsoft\Windows\System.
    // Clear blocking values when restoring system Win+V behavior.
    if enabled {
        if let Ok((sys_policy, _)) =
            hkcu.create_subkey("Software\\Policies\\Microsoft\\Windows\\System")
        {
            if sys_policy
                .get_value::<u32, _>("AllowClipboardHistory")
                .unwrap_or(1)
                == 0
            {
                let _ = sys_policy.delete_value("AllowClipboardHistory");
                needs_restart = true;
            }
            if sys_policy
                .get_value::<u32, _>("AllowCrossDeviceClipboard")
                .unwrap_or(1)
                == 0
            {
                let _ = sys_policy.delete_value("AllowCrossDeviceClipboard");
                needs_restart = true;
            }
        }
    }

    if needs_restart {
        restart_explorer().ok();
    }
    Ok(())
}

pub fn get_windows_clipboard_history() -> AppResult<bool> {
    use winreg::enums::*;
    use winreg::RegKey;
    let hkcu = RegKey::predef(HKEY_CURRENT_USER);

    let v_disabled = match hkcu
        .open_subkey("Software\\Microsoft\\Windows\\CurrentVersion\\Explorer\\Advanced")
    {
        Ok(key) => key
            .get_value::<String, _>("DisabledHotkeys")
            .unwrap_or_default()
            .to_uppercase()
            .contains('V'),
        Err(_) => false,
    };
    let history_enabled = match hkcu.open_subkey("Software\\Microsoft\\Clipboard") {
        Ok(key) => {
            key.get_value::<u32, _>("EnableClipboardHistory")
                .unwrap_or(1)
                != 0
        }
        Err(_) => true,
    };
    Ok(history_enabled && !v_disabled)
}

/// 一次 Win+V 注册表接管的结果。
#[derive(Debug, Clone, Copy, Default)]
pub struct WinVTakeoverOutcome {
    /// 注册表至少有一项被改写。
    pub changed: bool,
    /// DisabledHotkeys 被改写：Explorer 必须重启才会释放 shell 的 Win+V。
    pub restart_required: bool,
    /// 已发起一次自动重启 Explorer。
    pub restart_started: bool,
}

static WIN_V_EXPLORER_RESTARTED: AtomicBool = AtomicBool::new(false);

/// 让系统 Win+V 归属与当前主快捷键保持一致：用 Win+V 时禁用系统剪贴板历史与 shell 的
/// Win+V（低层键盘钩子吞不掉 shell 的热键，实测会双面板）；换别的键时还原。
/// 注册表只在 explorer 启动时读取，因此状态变化后会自动重启 explorer 使其立即生效。
pub fn sync_win_v_takeover(want: bool) -> WinVTakeoverOutcome {
    let have = get_registry_win_v_optimized_status();
    if want == have {
        return WinVTakeoverOutcome::default();
    }
    winpaste_core::info!(">>> [WIN+V] registry takeover: {} -> {}", have, want);
    let mut outcome = trigger_registry_win_v_optimization(want).unwrap_or_default();
    if outcome.changed {
        winpaste_core::info!(
            ">>> [WIN+V] registry updated (restart_required={})",
            outcome.restart_required
        );
        outcome.restart_started = restart_explorer_for_win_v("registry takeover changed");
    }
    outcome
}

fn restart_explorer_for_win_v(reason: &str) -> bool {
    match restart_explorer() {
        Ok(()) => {
            WIN_V_EXPLORER_RESTARTED.store(true, Ordering::SeqCst);
            winpaste_core::info!(">>> [WIN+V] restarting Explorer ({})", reason);
            true
        }
        Err(e) => {
            winpaste_core::error!(">>> [WIN+V] restart Explorer failed ({}): {}", reason, e);
            false
        }
    }
}

/// 注册表已经正确但 Explorer 仍占着 Win+V 时（例如上次写注册表后还没重启），
/// 本次进程生命周期内自动补一次 Explorer 重启，避免无限重启循环。
pub fn ensure_win_v_explorer_restarted(reason: &str) -> bool {
    if WIN_V_EXPLORER_RESTARTED.swap(true, Ordering::SeqCst) {
        return false;
    }
    match restart_explorer() {
        Ok(()) => {
            winpaste_core::info!(">>> [WIN+V] restarting Explorer ({})", reason);
            true
        }
        Err(e) => {
            WIN_V_EXPLORER_RESTARTED.store(false, Ordering::SeqCst);
            winpaste_core::error!(">>> [WIN+V] restart Explorer failed ({}): {}", reason, e);
            false
        }
    }
}

pub fn set_win_clipboard_disabled(_disabled: bool) -> AppResult<()> {
    set_windows_clipboard_history(!_disabled)
}

pub fn trigger_registry_win_v_optimization(enable: bool) -> AppResult<WinVTakeoverOutcome> {
    use winreg::enums::*;
    use winreg::RegKey;
    let hkcu = RegKey::predef(HKEY_CURRENT_USER);
    let mut changed = false;
    let mut restart_required = false;

    if let Ok((adv_key, _)) =
        hkcu.create_subkey("Software\\Microsoft\\Windows\\CurrentVersion\\Explorer\\Advanced")
    {
        let current: String = adv_key.get_value("DisabledHotkeys").unwrap_or_default();
        if enable && !current.to_uppercase().contains('V') {
            let _ = adv_key.set_value("DisabledHotkeys", &format!("{}V", current));
            changed = true;
            restart_required = true;
        } else if !enable && current.to_uppercase().contains('V') {
            let clean = current.to_uppercase().replace('V', "");
            if clean.is_empty() {
                let _ = adv_key.delete_value("DisabledHotkeys");
            } else {
                let _ = adv_key.set_value("DisabledHotkeys", &clean);
            }
            changed = true;
            restart_required = true;
        }
    }

    if let Ok((cb_key, _)) = hkcu.create_subkey("Software\\Microsoft\\Clipboard") {
        let val: u32 = if enable { 0 } else { 1 };
        let prev_history = cb_key.get_value::<u32, _>("EnableClipboardHistory").ok();
        let prev_cloud = cb_key.get_value::<u32, _>("EnableCloudClipboard").ok();
        let _ = cb_key.set_value("EnableClipboardHistory", &val);
        let _ = cb_key.set_value("EnableCloudClipboard", &val);
        if prev_history != Some(val) || prev_cloud != Some(val) {
            changed = true;
        }
    }

    // When disabling Win+V takeover, also clear policy-level lock that can keep Win+V unavailable
    // until a full reboot on some systems.
    if !enable {
        if let Ok((policy_key, _)) =
            hkcu.create_subkey("Software\\Microsoft\\Windows\\CurrentVersion\\Policies\\Explorer")
        {
            if policy_key
                .get_value::<u32, _>("DisallowClipboardHistory")
                .unwrap_or(0)
                != 0
            {
                let _ = policy_key.delete_value("DisallowClipboardHistory");
                changed = true;
            }
        }

        if let Ok((sys_policy, _)) =
            hkcu.create_subkey("Software\\Policies\\Microsoft\\Windows\\System")
        {
            if sys_policy
                .get_value::<u32, _>("AllowClipboardHistory")
                .unwrap_or(1)
                == 0
            {
                let _ = sys_policy.delete_value("AllowClipboardHistory");
                changed = true;
            }
            if sys_policy
                .get_value::<u32, _>("AllowCrossDeviceClipboard")
                .unwrap_or(1)
                == 0
            {
                let _ = sys_policy.delete_value("AllowCrossDeviceClipboard");
                changed = true;
            }
        }
    }
    Ok(WinVTakeoverOutcome {
        changed,
        restart_required,
        restart_started: false,
    })
}

pub fn is_registry_win_v_optimized() -> AppResult<bool> {
    Ok(get_registry_win_v_optimized_status())
}

pub fn get_registry_win_v_optimized_status() -> bool {
    use winreg::enums::*;
    use winreg::RegKey;
    let hkcu = RegKey::predef(HKEY_CURRENT_USER);
    let v_disabled = if let Ok(key) =
        hkcu.open_subkey("Software\\Microsoft\\Windows\\CurrentVersion\\Explorer\\Advanced")
    {
        key.get_value::<String, _>("DisabledHotkeys")
            .unwrap_or_default()
            .to_uppercase()
            .contains('V')
    } else {
        false
    };
    let history_enabled = match hkcu.open_subkey("Software\\Microsoft\\Clipboard") {
        Ok(key) => {
            key.get_value::<u32, _>("EnableClipboardHistory")
                .unwrap_or(1)
                != 0
        }
        Err(_) => true,
    };
    // 只看 DisabledHotkeys 会把"历史仍开着"误判成已完成接管：
    // 此时 Explorer 没重启过就照样弹系统面板，所以两项都必须完成。
    v_disabled && !history_enabled
}

pub fn restart_explorer() -> AppResult<()> {
    use std::os::windows::process::CommandExt;
    use std::process::Command;
    Command::new("cmd")
        .args(["/C", "taskkill /F /IM explorer.exe & start explorer.exe"])
        .creation_flags(0x08000000)
        .spawn()
        .map_err(|e| AppError::Internal(format!("重启资源管理器失败: {}", e)))?;
    Ok(())
}

pub fn quit(app: AppHandle) {
    EXIT_REQUESTED.store(true, Ordering::Relaxed);
    app.exit(0);
}

pub fn check_is_admin() -> bool {
    use std::ffi::c_void;
    use windows::Win32::Foundation::HANDLE;
    use windows::Win32::Security::{
        GetTokenInformation, TokenElevation, TOKEN_ELEVATION, TOKEN_QUERY,
    };
    use windows::Win32::System::Threading::{GetCurrentProcess, OpenProcessToken};

    unsafe {
        let mut token_handle = HANDLE::default();
        if OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &mut token_handle).is_ok() {
            let mut elevation = TOKEN_ELEVATION::default();
            let mut return_length = 0;
            let success = GetTokenInformation(
                token_handle,
                TokenElevation,
                Some(&mut elevation as *mut _ as *mut c_void),
                std::mem::size_of::<TOKEN_ELEVATION>() as u32,
                &mut return_length,
            );

            let _ = windows::Win32::Foundation::CloseHandle(token_handle);

            if success.is_ok() {
                return elevation.TokenIsElevated != 0;
            }
        }
    }
    false
}

pub fn set_data_path(app_handle: AppHandle, new_path: String) -> AppResult<()> {
    let clean_path = new_path.trim().to_string();
    let new_data_path = std::path::Path::new(&clean_path);
    if !new_data_path.exists() {
        return Err(AppError::Validation("Directory does not exist".to_string()));
    }

    let old_path_buf = app_handle.state::<AppDataDir>().0.lock().unwrap().clone();

    // 1. Migrate data folders if they exist in the OLD path
    {
        for folder in ["attachments", "emoji_favorites"] {
            let old_folder = old_path_buf.join(folder);
            let new_folder = new_data_path.join(folder);

            if old_folder.exists() && old_folder.is_dir() {
                if let Err(_) = std::fs::rename(&old_folder, &new_folder) {
                    if let Err(copy_err) = copy_dir_recursive(&old_folder, &new_folder) {
                        return Err(AppError::Internal(format!(
                            "Failed to copy {}: {}",
                            folder, copy_err
                        )));
                    } else {
                        let _ = std::fs::remove_dir_all(&old_folder);
                    }
                }
            }
        }

        // 1.2 Migrate database files (main + WAL/SHM)
        let db_files = ["clipboard.db", "clipboard.db-wal", "clipboard.db-shm"];
        for name in db_files {
            let old_db = old_path_buf.join(name);
            if !old_db.exists() {
                continue;
            }
            let new_db = new_data_path.join(name);
            if new_db.exists() {
                // Avoid overwriting any existing DB in new path
                let backup = new_data_path.join(format!("{}.backup", name));
                if backup.exists() {
                    let _ = std::fs::remove_file(&backup);
                }
                let _ = std::fs::rename(&new_db, &backup);
            }
            if let Err(_) = std::fs::rename(&old_db, &new_db) {
                if let Err(copy_err) = std::fs::copy(&old_db, &new_db) {
                    return Err(AppError::Internal(format!(
                        "Failed to copy {}: {}",
                        name, copy_err
                    )));
                } else {
                    let _ = std::fs::remove_file(&old_db);
                }
            }
        }
    }

    // 1.3 Rewrite internal attachment paths inside DB (if DB exists in new path)
    let new_db_path = new_data_path.join("clipboard.db");
    if new_db_path.exists() {
        rewrite_attachment_paths_in_db(&new_db_path, &old_path_buf, new_data_path)?;
        rewrite_emoji_favorites_in_db(&new_db_path, &old_path_buf, new_data_path)?;
    }

    // 2. Save new path to a persistent config file
    let config_dir = app_handle.path().app_data_dir().map_err(AppError::from)?;
    if !config_dir.exists() {
        std::fs::create_dir_all(&config_dir).map_err(AppError::from)?;
    }

    let redirect_file = config_dir.join("datapath.txt");
    std::fs::write(&redirect_file, &clean_path).map_err(AppError::from)?;

    Ok(())
}

fn rewrite_attachment_paths_in_db(
    db_path: &std::path::Path,
    old_base: &std::path::Path,
    new_base: &std::path::Path,
) -> AppResult<()> {
    let old_attach = old_base.join("attachments");
    let new_attach = new_base.join("attachments");
    let old_prefix = old_attach.to_string_lossy().to_string();
    let new_prefix = new_attach.to_string_lossy().to_string();
    if old_prefix == new_prefix {
        return Ok(());
    }

    let old_prefix_slash = old_prefix.replace('\\', "/");
    let new_prefix_slash = new_prefix.replace('\\', "/");

    let conn = Connection::open(db_path).map_err(AppError::from)?;

    let mut stmt = conn
        .prepare("SELECT id, content, html_content FROM clipboard_history WHERE is_external = 1 OR html_content IS NOT NULL")
        .map_err(AppError::from)?;

    let rows = stmt
        .query_map([], |row| {
            let id: i64 = row.get(0)?;
            let content: String = row.get(1)?;
            let html_content: Option<String> = row.get(2)?;
            Ok((id, content, html_content))
        })
        .map_err(AppError::from)?;

    for row in rows {
        let (id, content_raw, html_raw) = row.map_err(AppError::from)?;
        let mut content_new: Option<String> = None;
        let mut html_new: Option<String> = None;

        if let Some(updated) = rewrite_content_path(
            &content_raw,
            &old_prefix,
            &new_prefix,
            &old_prefix_slash,
            &new_prefix_slash,
        ) {
            content_new = Some(updated);
        }

        if let Some(html) = html_raw.as_ref() {
            if let Some(updated) = rewrite_html_paths(
                html,
                &old_prefix,
                &new_prefix,
                &old_prefix_slash,
                &new_prefix_slash,
            ) {
                html_new = Some(updated);
            }
        }

        if content_new.is_some() || html_new.is_some() {
            let content_final = content_new.as_ref().unwrap_or(&content_raw);
            let html_final = match html_new.as_ref() {
                Some(v) => Some(v.as_str()),
                None => html_raw.as_deref(),
            };
            conn.execute(
                "UPDATE clipboard_history SET content = ?1, html_content = ?2 WHERE id = ?3",
                params![content_final, html_final, id],
            )
            .map_err(AppError::from)?;
        }
    }

    Ok(())
}

fn rewrite_emoji_favorites_in_db(
    db_path: &std::path::Path,
    old_base: &std::path::Path,
    new_base: &std::path::Path,
) -> AppResult<()> {
    let old_dir = old_base.join("emoji_favorites");
    let new_dir = new_base.join("emoji_favorites");
    let old_prefix = old_dir.to_string_lossy().to_string();
    let new_prefix = new_dir.to_string_lossy().to_string();
    if old_prefix == new_prefix {
        return Ok(());
    }

    let old_prefix_slash = old_prefix.replace('\\', "/");
    let new_prefix_slash = new_prefix.replace('\\', "/");

    let conn = Connection::open(db_path).map_err(AppError::from)?;
    let value: Option<String> = conn
        .query_row(
            "SELECT value FROM settings WHERE key = 'app.emoji_favorites'",
            [],
            |row| row.get(0),
        )
        .optional()
        .map_err(AppError::from)?;

    let Some(raw) = value else {
        return Ok(());
    };
    let parsed: Vec<String> = match serde_json::from_str(&raw) {
        Ok(v) => v,
        Err(_) => return Ok(()),
    };

    let mut changed = false;
    let mut updated: Vec<String> = Vec::with_capacity(parsed.len());
    for path in parsed {
        let mut next = path.clone();
        if next.starts_with(&old_prefix) {
            next = format!("{}{}", new_prefix, &next[old_prefix.len()..]);
        } else if next.starts_with(&old_prefix_slash) {
            next = format!("{}{}", new_prefix_slash, &next[old_prefix_slash.len()..]);
        }
        if next != path {
            changed = true;
        }
        updated.push(next);
    }

    if changed {
        let serialized = serde_json::to_string(&updated).unwrap_or(raw);
        conn.execute(
            "UPDATE settings SET value = ?1 WHERE key = 'app.emoji_favorites'",
            params![serialized],
        )
        .map_err(AppError::from)?;
    }

    Ok(())
}

fn rewrite_content_path(
    value: &str,
    old_prefix: &str,
    new_prefix: &str,
    old_prefix_slash: &str,
    new_prefix_slash: &str,
) -> Option<String> {
    let replace_prefix = |v: &str| -> Option<String> {
        if v.starts_with(old_prefix) {
            return Some(format!("{}{}", new_prefix, &v[old_prefix.len()..]));
        }
        if v.starts_with(old_prefix_slash) {
            return Some(format!(
                "{}{}",
                new_prefix_slash,
                &v[old_prefix_slash.len()..]
            ));
        }
        None
    };

    if value.starts_with(ENCRYPT_PREFIX) {
        #[cfg(not(feature = "portable"))]
        {
            let plain = winpaste_infra::database::encryption::decrypt_value(value)
                .unwrap_or_else(|| value.to_string());
            if let Some(updated_plain) = replace_prefix(&plain) {
                let encrypted = winpaste_infra::database::encryption::encrypt_value(&updated_plain)
                    .unwrap_or(updated_plain);
                return Some(encrypted);
            }
        }
        return None;
    }

    replace_prefix(value)
}

fn rewrite_html_paths(
    value: &str,
    old_prefix: &str,
    new_prefix: &str,
    old_prefix_slash: &str,
    new_prefix_slash: &str,
) -> Option<String> {
    let replace_any = |v: &str| -> Option<String> {
        let mut updated = v.replace(old_prefix, new_prefix);
        updated = updated.replace(old_prefix_slash, new_prefix_slash);
        if updated == v {
            None
        } else {
            Some(updated)
        }
    };

    if value.starts_with(ENCRYPT_PREFIX) {
        #[cfg(not(feature = "portable"))]
        {
            let plain = winpaste_infra::database::encryption::decrypt_value(value)
                .unwrap_or_else(|| value.to_string());
            if let Some(updated_plain) = replace_any(&plain) {
                let encrypted = winpaste_infra::database::encryption::encrypt_value(&updated_plain)
                    .unwrap_or(updated_plain);
                return Some(encrypted);
            }
        }
        return None;
    }

    replace_any(value)
}

fn copy_dir_recursive(src: &std::path::Path, dst: &std::path::Path) -> std::io::Result<()> {
    if !dst.exists() {
        std::fs::create_dir_all(dst)?;
    }
    for entry in std::fs::read_dir(src)? {
        let entry = entry?;
        let ty = entry.file_type()?;
        let src_path = entry.path();
        let dst_path = dst.join(entry.file_name());
        if ty.is_dir() {
            copy_dir_recursive(&src_path, &dst_path)?;
        } else {
            std::fs::copy(&src_path, &dst_path)?;
        }
    }
    Ok(())
}
