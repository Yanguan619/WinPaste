use std::sync::atomic::Ordering;
use std::time::Duration;

use winpaste_core::app_state::SettingsState;
use winpaste_core::error::{AppError, AppResult};
use winpaste_core::global_state::{
    EXIT_REQUESTED, HOTKEY_STRING, WIN_V_RETRY_ACTIVE, WIN_V_TAKEOVER_PENDING, WIN_V_VIA_HOTKEY,
};
use winpaste_core::runtime::shortcut::Shortcut;
use winpaste_core::runtime::AppHandle;

use crate::app::setup::normalize_shortcut_string;

/// 串行化 Win+V 的"注销 + 注册"与后台重试，避免两边交叉注册出
/// "热键已注册但 WIN_V_VIA_HOTKEY 仍是 false" 的双触发状态。
static WIN_V_REGISTER_LOCK: std::sync::Mutex<()> = std::sync::Mutex::new(());

pub fn register_hotkey(app_handle: AppHandle, hotkey: String) -> AppResult<()> {
    winpaste_core::info!(">>> [DEBUG] Registering hotkey: {}", hotkey);
    {
        let mut guard = HOTKEY_STRING.lock().unwrap();
        *guard = hotkey.clone();
    }

    if let Some(settings) = app_handle.try_state::<SettingsState>() {
        let mut guard = settings.main_hotkey.lock().unwrap();
        *guard = hotkey.clone();
    }

    // 主快捷键换成/换离 Win+V 时，同步系统 Win+V 归属（否则系统剪贴板面板会跟着弹）
    let win_v = crate::app::hooks::is_win_v_hotkey(&hotkey);
    if let Some(db) = app_handle.try_state::<winpaste_infra::database::DbState>() {
        use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;
        let _ = db
            .settings_repo
            .set("app.use_win_v_shortcut", &win_v.to_string());
    }
    let takeover = crate::app::commands::system_cmd::sync_win_v_takeover(win_v);
    let mut restart_started = takeover.restart_started;
    let mut failure: Option<AppError> = None;
    if !win_v {
        WIN_V_TAKEOVER_PENDING.store(false, Ordering::SeqCst);
    }

    {
        let _guard = WIN_V_REGISTER_LOCK.lock().unwrap();
        let _ = app_handle.global_shortcut().unregister_all();
        // 从"钩子兜底"开始：注册成功后再切到系统热键，避免中间态双触发。
        WIN_V_VIA_HOTKEY.store(false, Ordering::SeqCst);

        if !hotkey.is_empty() {
            let normalized = normalize_shortcut_string(&hotkey);
            winpaste_core::info!(">>> [DEBUG] Normalized main hotkey: {}", normalized);
            if hotkey.eq_ignore_ascii_case("MouseMiddle") || hotkey.eq_ignore_ascii_case("MButton")
            {
                // Mouse middle handled in hooks
            } else {
                match normalized.parse::<Shortcut>() {
                    Ok(shortcut) => {
                        if win_v {
                            match app_handle.global_shortcut().register(shortcut) {
                                Ok(()) => {
                                    WIN_V_VIA_HOTKEY.store(true, Ordering::SeqCst);
                                    WIN_V_TAKEOVER_PENDING.store(false, Ordering::SeqCst);
                                    restart_started = false;
                                    winpaste_core::info!(">>> [WIN+V] registered as system hotkey");
                                }
                                Err(e) => {
                                    // 注册表刚改过时已经发起重启；否则补一次自动重启，
                                    // 覆盖“注册表已生效但 Explorer 仍是旧进程”的情况。
                                    let restarted = !restart_started
                                        && crate::app::commands::system_cmd::ensure_win_v_explorer_restarted(
                                            "Win+V is still owned by another process",
                                        );
                                    restart_started |= restarted;
                                    winpaste_core::info!(
                                        ">>> [WIN+V] register failed: {}; keyboard hook fallback",
                                        e
                                    );
                                    spawn_win_v_retry(app_handle.clone());
                                }
                            }
                        } else if let Err(e) = app_handle.global_shortcut().register(shortcut) {
                            let err_str = format!("{:?}", e);
                            winpaste_core::error!(
                                ">>> [DEBUG] Failed to register main hotkey: {}",
                                err_str
                            );
                            // 主热键失败不影响下面的副热键：它们各自独立注册。
                            failure =
                                Some(AppError::Internal(format!("快捷键注册失败: {}", err_str)));
                        }
                    }
                    Err(e) => {
                        winpaste_core::error!(">>> [DEBUG] Parse main hotkey failed: {:?}", e);
                        failure = Some(AppError::Validation(format!("快捷键格式无效: {:?}", e)));
                    }
                }
            }
        }
    }

    // Check and register other hotkeys
    let register_other = |val: String, name: &str| {
        if !val.is_empty() {
            let norm = normalize_shortcut_string(&val);
            if let Ok(shortcut) = norm.parse::<Shortcut>() {
                let res = app_handle.global_shortcut().register(shortcut);
                winpaste_core::info!(">>> [DEBUG] Register {} result: {:?}", name, res);
            }
        }
    };

    let settings = app_handle.state::<SettingsState>();
    #[cfg(feature = "clipboard")]
    let seq_mode = settings
        .sequential_mode
        .load(std::sync::atomic::Ordering::Relaxed);
    #[cfg(feature = "clipboard")]
    if seq_mode {
        register_other(
            settings.sequential_paste_hotkey.lock().unwrap().clone(),
            "sequential",
        );
    }
    #[cfg(feature = "clipboard")]
    register_other(settings.rich_paste_hotkey.lock().unwrap().clone(), "rich");
    register_other(settings.search_hotkey.lock().unwrap().clone(), "search");
    #[cfg(feature = "screen-capture")]
    register_other(
        settings.screenshot_hotkey.lock().unwrap().clone(),
        "screenshot",
    );
    #[cfg(feature = "screen-capture")]
    register_other(settings.record_hotkey.lock().unwrap().clone(), "record");

    if win_v && !WIN_V_VIA_HOTKEY.load(Ordering::SeqCst) {
        let text = if restart_started {
            "Win+V 接管中：正在自动重启资源管理器，请稍候"
        } else {
            "Win+V 暂时被占用，正在后台自动重试；如未生效请在设置中重启资源管理器"
        };
        if crate::services::ipc::link::is_connected() {
            crate::services::ipc::link::send(crate::services::ipc::proto::Msg {
                t: "toast".to_string(),
                text: text.to_string(),
                ..Default::default()
            });
        } else {
            // UI 还没连上：ready 时补发一次，避免启动阶段的提示丢失。
            WIN_V_TAKEOVER_PENDING.store(true, Ordering::SeqCst);
        }
    }

    match failure {
        Some(e) => Err(e),
        None => Ok(()),
    }
}

/// Explorer 仍占着 Win+V 时，`RegisterHotKey` 会一直返回 1409（热键已注册）。
/// Explorer 自动重启完成后，这里会把 Win+V 自动接过来；
/// 常驻一个低频重试任务即可，不阻塞热键线程。
fn spawn_win_v_retry(app_handle: AppHandle) {
    if WIN_V_RETRY_ACTIVE.swap(true, Ordering::SeqCst) {
        return;
    }
    winpaste_core::runtime::spawn(async move {
        let mut attempts = 0u32;
        loop {
            tokio::time::sleep(Duration::from_secs(3)).await;
            if EXIT_REQUESTED.load(Ordering::Relaxed) {
                break;
            }
            if WIN_V_VIA_HOTKEY.load(Ordering::Relaxed) {
                continue;
            }
            let current = HOTKEY_STRING
                .lock()
                .map(|guard| guard.clone())
                .unwrap_or_default();
            if !crate::app::hooks::is_win_v_hotkey(&current) {
                continue;
            }
            let normalized = normalize_shortcut_string(&current);
            let Ok(shortcut) = normalized.parse::<Shortcut>() else {
                continue;
            };

            let _guard = WIN_V_REGISTER_LOCK.lock().unwrap();
            // 等锁期间用户可能已经切走快捷键，或主注册路径已经接管成功。
            let current = HOTKEY_STRING
                .lock()
                .map(|guard| guard.clone())
                .unwrap_or_default();
            if !crate::app::hooks::is_win_v_hotkey(&current)
                || WIN_V_VIA_HOTKEY.load(Ordering::Relaxed)
            {
                continue;
            }
            match app_handle.global_shortcut().register(shortcut) {
                Ok(()) => {
                    WIN_V_VIA_HOTKEY.store(true, Ordering::SeqCst);
                    WIN_V_TAKEOVER_PENDING.store(false, Ordering::SeqCst);
                    winpaste_core::info!(">>> [WIN+V] registered after Explorer restart");
                }
                Err(e) => {
                    attempts += 1;
                    if attempts <= 3 || attempts.is_multiple_of(20) {
                        winpaste_core::info!(">>> [WIN+V] retry {} failed: {}", attempts, e);
                    }
                }
            }
        }
        WIN_V_RETRY_ACTIVE.store(false, Ordering::SeqCst);
    });
}

pub fn test_hotkey_available(app_handle: AppHandle, hotkey: String) -> AppResult<bool> {
    winpaste_core::info!(">>> [DEBUG] Testing hotkey available: {}", hotkey);
    if hotkey.is_empty()
        || hotkey.eq_ignore_ascii_case("MouseMiddle")
        || hotkey.eq_ignore_ascii_case("MButton")
        || crate::app::hooks::is_win_v_hotkey(&hotkey)
    {
        return Ok(true);
    }

    let normalized = normalize_shortcut_string(&hotkey);
    winpaste_core::info!(">>> [DEBUG] Testing normalized: {}", normalized);
    let shortcut = match normalized.parse::<Shortcut>() {
        Ok(s) => s,
        Err(e) => {
            winpaste_core::info!(">>> [DEBUG] Test parse failed: {:?}", e);
            return Err(AppError::Validation("快捷键格式无效".to_string()));
        }
    };

    // Only probe the candidate combo: unregistering everything (the old
    // implementation) silently dropped the screenshot/record/search hotkeys
    // when the test finished, because only the main one was re-registered.
    match app_handle.global_shortcut().register(shortcut.clone()) {
        Ok(_) => {
            let _ = app_handle.global_shortcut().unregister(shortcut);
            Ok(true)
        }
        Err(e) => {
            let err_str = format!("{:?}", e);
            winpaste_core::error!(">>> [DEBUG] Test register failed: {:?}", err_str);
            let already_registered = err_str.contains("AlreadyRegistered")
                || err_str.contains("热键已注册")
                || err_str.contains("0x80070581");
            let user_msg = if already_registered {
                "该快捷键已被其他程序占用".to_string()
            } else {
                "快捷键不可用".to_string()
            };
            Err(AppError::Validation(user_msg))
        }
    }
}
