#[cfg(target_os = "windows")]
use crate::app::hooks::{keyboard_proc, mouse_proc};
use crate::app::window_manager::toggle_window;
#[cfg(feature = "clipboard")]
use crate::services::encryption_queue::init_encryption_queue;
#[cfg(feature = "clipboard")]
use crate::services::sensitive_align::spawn_sensitive_alignment;
use std::ptr::null_mut;
use std::sync::atomic::{AtomicBool, Ordering};
use windows::core::PCWSTR;
#[cfg(target_os = "windows")]
use windows::Win32::Foundation::HINSTANCE;
#[cfg(target_os = "windows")]
use windows::Win32::System::LibraryLoader::{
    GetModuleHandleExW, GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS,
    GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
};
#[cfg(feature = "clipboard")]
use winpaste_core::app_state::EncryptionQueueState;
use winpaste_core::app_state::{AppDataDir, PasteQueue, SessionHistory, SettingsState};
use winpaste_core::global_state::*;
use winpaste_core::info;
use winpaste_core::runtime::{App, AppHandle};
use winpaste_infra::database::{self, DbState};
use winpaste_infra::infrastructure::repository::clipboard_repo::SqliteClipboardRepository;
use winpaste_infra::infrastructure::repository::settings_repo::{
    SettingsRepository, SqliteSettingsRepository,
};
use winpaste_infra::infrastructure::repository::sticky_repo::SqliteStickyRepository;
use winpaste_infra::infrastructure::repository::tag_repo::SqliteTagRepository;
use winpaste_infra::infrastructure::windows_ext::WindowExt;

pub fn init(app: &App) -> Result<(), Box<dyn std::error::Error>> {
    let app_handle = app.handle().clone();

    // Initialize GLOBAL_APP_HANDLE for Win32 hooks
    let _ = GLOBAL_APP_HANDLE.set(app_handle.clone());
    winpaste_core::runtime::shortcut::set_handler(handle_global_shortcut);

    // 1. Data Directory & Migration
    crate::boot_trace("setup: resolving data dir");
    let app_dir = resolve_data_dir(app)?;
    crate::boot_trace("setup: data dir resolved");

    // 2. Logger Initialization
    winpaste_core::logger::init(app_dir.join("winpaste.log"));
    crate::boot_trace("setup: logger ready");
    info!(">>> [STARTUP] data dir: {}", app_dir.display());
    info!(">>> [STARTUP] winpaste starting up...");

    // 3. Database Initialization
    let db_path = app_dir.join("clipboard.db");
    let db_path_str = db_path.to_string_lossy();
    let conn = database::init_db(&db_path_str).map_err(|e| {
        let err_msg = format!("数据库初始化失败: {}", e);
        WindowExt::show_error_box("winpaste 启动错误", &err_msg);
        e
    })?;
    let conn_arc = std::sync::Arc::new(std::sync::Mutex::new(conn));
    // Dedicated read-only connection for search (see DbState::search_repo).
    // Falls back to the shared connection when the file cannot be opened
    // read-only (e.g. a WAL database on read-only media).
    let search_conn =
        rusqlite::Connection::open_with_flags(&db_path, rusqlite::OpenFlags::SQLITE_OPEN_READ_ONLY)
            .ok()
            .map(|conn| {
                let _ = conn.busy_timeout(std::time::Duration::from_millis(2000));
                conn
            });
    match &search_conn {
        Some(_) => info!("[DB] dedicated read-only search connection opened"),
        None => winpaste_core::error!(
            "[DB] read-only search connection unavailable; falling back to the shared connection"
        ),
    }
    let settings_repo = SqliteSettingsRepository::new(conn_arc.clone());

    // 4. Initial Settings & Reset Safety
    apply_startup_resets(&settings_repo);

    let settings = load_settings(&settings_repo);
    // 面板图钉是持久化设置：粘贴时引擎按它决定要不要隐藏/抢焦点，启动时
    // 必须从库里恢复，否则重启后图钉看着是开的、引擎却按"未钉住"处理。
    WINDOW_PINNED.store(
        settings_repo
            .get("app.window_pinned")
            .ok()
            .flatten()
            .as_deref()
            == Some("true"),
        Ordering::Relaxed,
    );

    // 5. App State Management
    setup_state(
        app,
        conn_arc.clone(),
        search_conn,
        &settings,
        app_dir.clone(),
    );
    #[cfg(feature = "clipboard")]
    app.manage(EncryptionQueueState(init_encryption_queue(
        app_handle.clone(),
    )));
    #[cfg(feature = "clipboard")]
    spawn_sensitive_alignment(app_handle.clone());

    // 5.1 启动时先按规则清理一次：否则只有"复制一次"才会触发，
    // 长时间不复制时超线的垃圾记录会一直留着。
    #[cfg(feature = "clipboard")]
    run_startup_cleanup(app);

    // 5.2 自绘面板（mygo UI 进程）的管道服务；未启用时什么都不做。
    crate::boot_trace("setup: starting ipc");
    crate::services::ipc::start(&app_handle);
    crate::boot_trace("setup: ipc started");

    // 7. Background Services & Monitors
    #[cfg(feature = "clipboard")]
    crate::services::clipboard_ops::cleanup_svg_temp_files();
    start_services(app, &settings, app_handle.clone());

    // 7.5 Pre-detect Everything status at startup (once, never re-detect on window show)
    #[cfg(feature = "app-search")]
    winpaste_infra::infrastructure::windows_api::everything_search::init_everything_status();

    // 8. Tray (owned by the Go host; the engine has no window at all now).

    // 10. Win32 Hook Initialization
    #[cfg(target_os = "windows")]
    {
        let (tx, rx) = tokio::sync::mpsc::unbounded_channel();
        let _ = INPUT_SENDER.set(tx);
        crate::app::hooks::start_input_worker(app_handle.clone(), rx);
        init_win32_hooks(app);
    }

    Ok(())
}

/// 启动时执行一次存储清理（规则见 ClipboardRepository::enforce_limit_with_conn）。
/// 前端此刻还没加载，不需要发事件，清理结果只记日志。
#[cfg(feature = "clipboard")]
fn run_startup_cleanup(app: &App) {
    let db_state = app.state::<DbState>();
    let data_dir = match app.state::<AppDataDir>().0.lock() {
        Ok(dir) => dir.clone(),
        Err(_) => return,
    };
    let conn = match db_state.conn.lock() {
        Ok(conn) => conn,
        Err(_) => return,
    };
    match db_state
        .repo
        .enforce_limit_with_conn(&conn, Some(&data_dir))
    {
        Ok(deleted) if !deleted.is_empty() => {
            info!(
                "[STARTUP] storage cleanup removed {} entries",
                deleted.len()
            )
        }
        Ok(_) => info!("[STARTUP] storage cleanup: nothing to remove"),
        Err(e) => winpaste_core::error!("[STARTUP] storage cleanup failed: {}", e),
    }
}

fn resolve_data_dir(app: &App) -> Result<std::path::PathBuf, Box<dyn std::error::Error>> {
    let default_app_dir = app.path().app_data_dir()?;

    // Cleanup temp files
    std::thread::Builder::new()
        .name("temp-cleanup".to_string())
        .stack_size(1_048_576)
        .spawn(|| {
            let temp_dir = std::env::temp_dir();
            if let Ok(entries) = std::fs::read_dir(&temp_dir) {
                for entry in entries.flatten() {
                    if let Ok(name) = entry.file_name().into_string() {
                        if name.starts_with("winpaste_Clip_") {
                            let _ = std::fs::remove_file(entry.path());
                        }
                    }
                }
            }
        })
        .expect("spawn temp-cleanup thread");

    let redirect_file = default_app_dir.join("datapath.txt");
    let mut app_dir = if redirect_file.exists() {
        if let Ok(content) = std::fs::read_to_string(&redirect_file) {
            let custom_path = content.trim();
            if !custom_path.is_empty() && std::path::Path::new(custom_path).exists() {
                std::path::PathBuf::from(custom_path)
            } else {
                default_app_dir.clone()
            }
        } else {
            default_app_dir.clone()
        }
    } else {
        default_app_dir.clone()
    };

    // Portable mode check
    if let Ok(exe_path) = std::env::current_exe() {
        if let Some(exe_dir) = exe_path.parent() {
            let portable_data = exe_dir.join("data");
            if portable_data.exists() && portable_data.is_dir() {
                app_dir = portable_data;
            }
        }
    }

    std::fs::create_dir_all(&app_dir)?;
    Ok(app_dir)
}

fn apply_startup_resets(repo: &impl SettingsRepository) {
    let paste_method = repo
        .get("app.paste_method")
        .unwrap_or(Some("shift_insert".to_string()))
        .unwrap_or("shift_insert".to_string());
    if paste_method == "game_mode" && !crate::app::commands::system_cmd::check_is_admin() {
        info!(">>> [STARTUP] Game Mode active without Admin privileges. Resetting to default.");
        if let Err(e) = repo.set("app.paste_method", "shift_insert") {
            winpaste_core::error!("Failed to reset paste_method: {}", e);
        }
    }

    // Clear default Alt+F search hotkey to avoid conflicts for existing users
    if let Ok(Some(search_hotkey)) = repo.get("app.search_hotkey") {
        if search_hotkey == "Alt+F" {
            info!(">>> [STARTUP] Clearing default Alt+F search hotkey to prevent conflicts.");
            if let Err(e) = repo.set("app.search_hotkey", "") {
                winpaste_core::error!("Failed to clear search_hotkey: {}", e);
            }
        }
    }

    // 管理员权限开机自启动：设置变更需要提权时，前端会先保存意图再重启为管理员。
    // 这里在（提权）启动时把意图落地为任务计划程序的实际状态。
    let autostart_admin = repo
        .get("app.autostart_admin")
        .unwrap_or(Some("false".to_string()))
        .unwrap_or("false".to_string());
    let task_exists = crate::app::commands::system_cmd::is_autostart_admin_enabled();
    if autostart_admin == "true" {
        if !task_exists {
            info!(">>> [STARTUP] Applying pending admin autostart (create task).");
            let _ = crate::app::commands::system_cmd::set_autostart_admin(true);
        }
    } else if task_exists && crate::app::commands::system_cmd::check_is_admin() {
        info!(">>> [STARTUP] Admin autostart disabled by user, removing task.");
        let _ = crate::app::commands::system_cmd::set_autostart_admin(false);
    }
}

pub struct StartupSettings {
    pub color_mode: String,
    pub persistent: bool,
    pub capture_files: bool,
    pub capture_rich_text: bool,
    pub deduplicate: bool,
    pub silent_start: bool,
    pub delete_after_paste: bool,
    pub privacy_protection: bool,
    pub privacy_kinds: String,
    pub privacy_custom: String,
    pub sequential_mode: bool,
    pub sequential_hotkey: String,
    pub rich_paste_hotkey: String,
    pub search_hotkey: String,
    pub screenshot_hotkey: String,
    pub record_hotkey: String,
    pub ocr_hotkey: String,
    pub sound_enabled: bool,
    pub hide_tray_icon: bool,
    pub lightweight_mode: bool,
    pub edge_docking: bool,
    pub follow_mouse: bool,
    pub follow_caret: bool,
    pub main_hotkey: String,
    pub quick_paste_enabled: bool,
    pub arrow_key_selection: bool,
    pub paste_method: String,
}

fn load_settings(repo: &impl SettingsRepository) -> StartupSettings {
    StartupSettings {
        color_mode: repo
            .get("app.color_mode")
            .unwrap_or(Some("dark".to_string()))
            .unwrap_or("dark".to_string()),
        persistent: repo
            .get("app.persistent")
            .unwrap_or(Some("true".to_string()))
            .map(|v| v == "true")
            .unwrap_or(true),
        capture_files: repo
            .get("app.capture_files")
            .unwrap_or(Some("true".to_string()))
            .map(|v| v == "true")
            .unwrap_or(true),
        capture_rich_text: repo
            .get("app.capture_rich_text")
            .unwrap_or(Some("false".to_string()))
            .map(|v| v == "true")
            .unwrap_or(false),
        deduplicate: repo
            .get("app.deduplicate")
            .unwrap_or(Some("true".to_string()))
            .map(|v| v == "true")
            .unwrap_or(true),
        silent_start: repo
            .get("app.silent_start")
            .unwrap_or(Some("true".to_string()))
            .map(|v| v == "true")
            .unwrap_or(true),
        delete_after_paste: repo
            .get("app.delete_after_paste")
            .unwrap_or(Some("false".to_string()))
            .map(|v| v == "true")
            .unwrap_or(false),
        privacy_protection: repo
            .get("app.privacy_protection")
            .unwrap_or(Some("true".to_string()))
            .map(|v| v == "true")
            .unwrap_or(true),
        privacy_kinds: repo
            .get("app.privacy_protection_kinds")
            .unwrap_or(Some("phone,idcard,email,secret".to_string()))
            .unwrap_or("phone,idcard,email,secret".to_string()),
        privacy_custom: repo
            .get("app.privacy_protection_custom_rules")
            .unwrap_or(Some("".to_string()))
            .unwrap_or("".to_string()),
        sequential_mode: repo
            .get("app.sequential_mode")
            .unwrap_or(Some("false".to_string()))
            .map(|v| v == "true")
            .unwrap_or(false),
        sequential_hotkey: repo
            .get("app.sequential_hotkey")
            .unwrap_or(Some("Alt+V".to_string()))
            .unwrap_or("Alt+V".to_string()),
        rich_paste_hotkey: repo
            .get("app.rich_paste_hotkey")
            .unwrap_or(Some("Ctrl+Shift+Z".to_string()))
            .unwrap_or("Ctrl+Shift+Z".to_string()),
        search_hotkey: repo
            .get("app.search_hotkey")
            .unwrap_or(Some("".to_string()))
            .unwrap_or("".to_string()),
        screenshot_hotkey: repo
            .get("app.screenshot_hotkey")
            .unwrap_or(Some("Ctrl+Shift+X".to_string()))
            .unwrap_or("Ctrl+Shift+X".to_string()),
        record_hotkey: repo
            .get("app.record_hotkey")
            .unwrap_or(Some("Ctrl+Shift+R".to_string()))
            .unwrap_or("Ctrl+Shift+R".to_string()),
        ocr_hotkey: repo
            .get("app.ocr_hotkey")
            .unwrap_or(Some("".to_string()))
            .unwrap_or("".to_string()),
        sound_enabled: repo
            .get("app.sound_enabled")
            .unwrap_or(Some("false".to_string()))
            .map(|v| v == "true")
            .unwrap_or(false),
        hide_tray_icon: repo
            .get("app.hide_tray_icon")
            .unwrap_or(Some("false".to_string()))
            .map(|v| v == "true")
            .unwrap_or(false),
        lightweight_mode: repo
            .get("app.lightweight_mode")
            .unwrap_or(Some("false".to_string()))
            .map(|v| v == "true")
            .unwrap_or(false),
        edge_docking: repo
            .get("app.edge_docking")
            .unwrap_or(Some("false".to_string()))
            .map(|v| v == "true")
            .unwrap_or(false),
        follow_mouse: repo
            .get("app.follow_mouse")
            .unwrap_or(Some("true".to_string()))
            .map(|v| v == "true")
            .unwrap_or(true),
        follow_caret: repo
            .get("app.follow_caret")
            .unwrap_or(Some("false".to_string()))
            .map(|v| v == "true")
            .unwrap_or(false),
        main_hotkey: repo
            .get("app.hotkey")
            .unwrap_or(Some("Win+V".to_string()))
            .unwrap_or("Win+V".to_string()),
        quick_paste_enabled: repo
            .get("app.quick_paste_enabled")
            .unwrap_or(Some("true".to_string()))
            .map(|v| v == "true")
            .unwrap_or(true),
        arrow_key_selection: repo
            .get("app.arrow_key_selection")
            .unwrap_or(Some("false".to_string()))
            .map(|v| v == "true")
            .unwrap_or(false),
        paste_method: repo
            .get("app.paste_method")
            .unwrap_or(Some("shift_insert".to_string()))
            .unwrap_or("shift_insert".to_string()),
    }
}

fn setup_state(
    app: &App,
    conn_arc: std::sync::Arc<std::sync::Mutex<rusqlite::Connection>>,
    search_conn: Option<rusqlite::Connection>,
    s: &StartupSettings,
    app_dir: std::path::PathBuf,
) {
    let repo = SqliteClipboardRepository::new(conn_arc.clone());
    let search_repo = match search_conn {
        Some(conn) => {
            SqliteClipboardRepository::new(std::sync::Arc::new(std::sync::Mutex::new(conn)))
        }
        None => SqliteClipboardRepository::new(conn_arc.clone()),
    };
    let settings_repo = SqliteSettingsRepository::new(conn_arc.clone());
    let tag_repo = SqliteTagRepository::new(conn_arc.clone());
    let sticky_repo = SqliteStickyRepository::new(conn_arc.clone());
    app.manage(DbState {
        conn: conn_arc,
        repo,
        search_repo,
        settings_repo,
        tag_repo,
        sticky_repo,
    });

    app.manage(SettingsState {
        deduplicate: AtomicBool::new(s.deduplicate),
        persistent: AtomicBool::new(s.persistent),
        color_mode: std::sync::Mutex::new(s.color_mode.clone()),
        capture_files: AtomicBool::new(s.capture_files),
        capture_rich_text: AtomicBool::new(s.capture_rich_text),
        silent_start: AtomicBool::new(s.silent_start),
        delete_after_paste: AtomicBool::new(s.delete_after_paste),
        privacy_protection: AtomicBool::new(s.privacy_protection),
        privacy_protection_kinds: std::sync::Mutex::new(
            s.privacy_kinds
                .split(',')
                .map(|x| x.trim().to_string())
                .collect(),
        ),
        privacy_protection_custom_rules: std::sync::Mutex::new(
            s.privacy_custom
                .lines()
                .map(|x| x.trim().to_string())
                .collect(),
        ),
        sequential_mode: AtomicBool::new(s.sequential_mode),
        sequential_paste_hotkey: std::sync::Mutex::new(s.sequential_hotkey.clone()),
        rich_paste_hotkey: std::sync::Mutex::new(s.rich_paste_hotkey.clone()),
        search_hotkey: std::sync::Mutex::new(s.search_hotkey.clone()),
        screenshot_hotkey: std::sync::Mutex::new(s.screenshot_hotkey.clone()),
        record_hotkey: std::sync::Mutex::new(s.record_hotkey.clone()),
        ocr_hotkey: std::sync::Mutex::new(s.ocr_hotkey.clone()),
        sound_enabled: AtomicBool::new(s.sound_enabled),
        hide_tray_icon: AtomicBool::new(s.hide_tray_icon),
        lightweight_mode: AtomicBool::new(s.lightweight_mode),
        edge_docking: AtomicBool::new(s.edge_docking),
        follow_mouse: AtomicBool::new(s.follow_mouse),
        follow_caret: AtomicBool::new(s.follow_caret),
        arrow_key_selection: AtomicBool::new(s.arrow_key_selection),
        main_hotkey: std::sync::Mutex::new(s.main_hotkey.clone()),
        quick_paste_enabled: AtomicBool::new(s.quick_paste_enabled),
        paste_method: std::sync::Mutex::new(s.paste_method.clone()),
    });

    app.manage(SessionHistory(std::sync::Mutex::new(
        std::collections::VecDeque::new(),
    )));
    app.manage(AppDataDir(std::sync::Mutex::new(app_dir)));
    app.manage(PasteQueue::default());
}

fn start_services(app: &App, s: &StartupSettings, app_handle: AppHandle) {
    winpaste_infra::infrastructure::windows_api::window_tracker::start_window_tracking(
        app_handle.clone(),
    );
    #[cfg(feature = "clipboard")]
    crate::services::clipboard::start_clipboard_monitor(app_handle.clone());

    let db_state = app.state::<DbState>();

    // Daily app announcement ping
    init_announcement_ping(app, &db_state.settings_repo);

    // Register initial hotkey
    let hotkey_str = s.main_hotkey.clone();
    {
        let mut guard = HOTKEY_STRING.lock().unwrap();
        *guard = hotkey_str.clone();
    }
    if !hotkey_str.is_empty() {
        let _ = crate::app::commands::register_hotkey(app_handle.clone(), hotkey_str);
    }

    use winpaste_core::runtime::shortcut::Shortcut;

    // Sequential Hotkey (only register when mode is enabled)
    #[cfg(feature = "clipboard")]
    if s.sequential_mode {
        if let Ok(shortcut) = normalize_shortcut_string(&s.sequential_hotkey).parse::<Shortcut>() {
            let _ = app.global_shortcut().register(shortcut);
        }
    }

    // Rich Paste Hotkey
    #[cfg(feature = "clipboard")]
    if !s.rich_paste_hotkey.is_empty() {
        if let Ok(shortcut) = normalize_shortcut_string(&s.rich_paste_hotkey).parse::<Shortcut>() {
            let _ = app.global_shortcut().register(shortcut);
        }
    }

    // Search Hotkey (show window + focus search box)
    if !s.search_hotkey.is_empty() {
        if let Ok(shortcut) = normalize_shortcut_string(&s.search_hotkey).parse::<Shortcut>() {
            let _ = app.global_shortcut().register(shortcut);
        }
    }

    // Screenshot overlay (the UI process captures and edits).
    #[cfg(feature = "screen-capture")]
    if !s.screenshot_hotkey.is_empty() {
        if let Ok(shortcut) = normalize_shortcut_string(&s.screenshot_hotkey).parse::<Shortcut>() {
            let _ = app.global_shortcut().register(shortcut);
        }
    }

    // Screen recording overlay (same UI, recording mode).
    #[cfg(feature = "screen-capture")]
    if !s.record_hotkey.is_empty() {
        if let Ok(shortcut) = normalize_shortcut_string(&s.record_hotkey).parse::<Shortcut>() {
            let _ = app.global_shortcut().register(shortcut);
        }
    }

    // Direct OCR: same overlay, OCR quick action armed.
    #[cfg(feature = "screen-capture")]
    if !s.ocr_hotkey.is_empty() {
        if let Ok(shortcut) = normalize_shortcut_string(&s.ocr_hotkey).parse::<Shortcut>() {
            let _ = app.global_shortcut().register(shortcut);
        }
    }
}

fn init_announcement_ping(app: &App, repo: &impl SettingsRepository) {
    let machine_id = crate::app::system::get_machine_id();
    let stored_anon_id = repo.get("app.anon_id").unwrap_or(None);
    let anon_id = stored_anon_id
        .as_deref()
        .and_then(crate::app::system::normalize_anon_id)
        .unwrap_or_else(|| crate::app::system::build_anon_id(&machine_id));

    if stored_anon_id
        .as_deref()
        .map(|value| value.trim() != anon_id)
        .unwrap_or(true)
    {
        let _ = repo.set("app.anon_id", &anon_id);
    }

    let today = chrono::Utc::now().format("%Y-%m-%d").to_string();
    if repo.get("app.last_ping_date").unwrap_or(None).as_deref() != Some(&today) {
        let _ = repo.set("app.last_ping_date", &today);
        let version = app.package_info().version.to_string();
        if let Ok(base_url) = std::env::var("WINPASTE_ANNOUNCEMENT_PING_URL") {
            let base_url = base_url.trim().to_string();
            if !base_url.is_empty() {
                std::thread::Builder::new()
                    .name("announce-ping".to_string())
                    .stack_size(1_048_576)
                    .spawn(move || {
                        let sep = if base_url.contains('?') { "&" } else { "?" };
                        let ping_url = format!(
                            "{}{}v={}&id={}",
                            base_url,
                            sep,
                            urlencoding::encode(&version),
                            urlencoding::encode(&anon_id)
                        );
                        ping_announcement(&ping_url);
                    })
                    .expect("spawn announce-ping thread");
            }
        }
    }
}

#[cfg(target_os = "windows")]
fn ping_announcement(url: &str) {
    use std::ffi::c_void;

    type InternetHandle = *mut c_void;

    #[link(name = "wininet")]
    extern "system" {
        fn InternetOpenW(
            agent: *const u16,
            access_type: u32,
            proxy: *const u16,
            proxy_bypass: *const u16,
            flags: u32,
        ) -> InternetHandle;
        fn InternetOpenUrlW(
            internet: InternetHandle,
            url: *const u16,
            headers: *const u16,
            headers_length: u32,
            flags: u32,
            context: usize,
        ) -> InternetHandle;
        fn InternetSetOptionW(
            internet: InternetHandle,
            option: u32,
            buffer: *mut c_void,
            length: u32,
        ) -> i32;
        fn InternetCloseHandle(internet: InternetHandle) -> i32;
    }

    const INTERNET_OPTION_CONNECT_TIMEOUT: u32 = 2;
    const INTERNET_OPTION_SEND_TIMEOUT: u32 = 5;
    const INTERNET_OPTION_RECEIVE_TIMEOUT: u32 = 6;
    const INTERNET_FLAG_RELOAD: u32 = 0x8000_0000;
    const INTERNET_FLAG_NO_CACHE_WRITE: u32 = 0x0400_0000;
    const INTERNET_FLAG_NO_COOKIES: u32 = 0x0008_0000;
    const INTERNET_FLAG_NO_UI: u32 = 0x0000_0200;

    let wide = |value: &str| {
        value
            .encode_utf16()
            .chain(std::iter::once(0))
            .collect::<Vec<_>>()
    };
    let agent = wide("WinPaste/1.0");
    let target = wide(url);

    unsafe {
        let session = InternetOpenW(agent.as_ptr(), 0, std::ptr::null(), std::ptr::null(), 0);
        if session.is_null() {
            return;
        }

        let mut timeout_ms: u32 = 10_000;
        for option in [
            INTERNET_OPTION_CONNECT_TIMEOUT,
            INTERNET_OPTION_SEND_TIMEOUT,
            INTERNET_OPTION_RECEIVE_TIMEOUT,
        ] {
            let _ = InternetSetOptionW(
                session,
                option,
                (&mut timeout_ms as *mut u32).cast::<c_void>(),
                std::mem::size_of::<u32>() as u32,
            );
        }

        let request = InternetOpenUrlW(
            session,
            target.as_ptr(),
            std::ptr::null(),
            0,
            INTERNET_FLAG_RELOAD
                | INTERNET_FLAG_NO_CACHE_WRITE
                | INTERNET_FLAG_NO_COOKIES
                | INTERNET_FLAG_NO_UI,
            0,
        );
        if !request.is_null() {
            let _ = InternetCloseHandle(request);
        }
        let _ = InternetCloseHandle(session);
    }
}

#[cfg(not(target_os = "windows"))]
fn ping_announcement(_url: &str) {}

fn init_win32_hooks(_app: &App) {
    std::thread::Builder::new()
        .name("win32-hooks".to_string())
        .stack_size(2_097_152)
        .spawn(move || {
            use windows::Win32::System::SystemInformation::GetTickCount;
            use windows::Win32::UI::WindowsAndMessaging::{
                DispatchMessageW, GetMessageW, SetWindowsHookExW, TranslateMessage,
                UnhookWindowsHookEx, HHOOK, MSG, WH_KEYBOARD_LL, WH_MOUSE_LL,
            };
            const WM_APP_REINSTALL_HOOKS: u32 = 0x8000 + 0x51;

            unsafe {
                HOOK_THREAD_ID.store(
                    windows::Win32::System::Threading::GetCurrentThreadId(),
                    Ordering::Relaxed,
                );
                let mut module = windows::Win32::Foundation::HMODULE::default();
                GetModuleHandleExW(
                    GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS
                        | GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
                    PCWSTR(keyboard_proc as *const () as *const u16),
                    &mut module,
                )
                .expect("Failed to get hook module handle");
                let h_instance = HINSTANCE(module.0);
                let mut h_hook =
                    SetWindowsHookExW(WH_KEYBOARD_LL, Some(keyboard_proc), Some(h_instance), 0)
                        .expect("Failed to set hook");
                HOOK_HANDLE.store(h_hook.0 as _, Ordering::SeqCst);
                let mut h_mouse_hook =
                    SetWindowsHookExW(WH_MOUSE_LL, Some(mouse_proc), Some(h_instance), 0)
                        .expect("Failed to set mouse hook");
                HOOK_MOUSE_HANDLE.store(h_mouse_hook.0 as _, Ordering::SeqCst);
                crate::app::hooks::sync_modifier_state_from_os();
                V_KEY_DOWN.store(false, Ordering::SeqCst);
                HOOK_LAST_EVENT_TICK.store(GetTickCount(), Ordering::Relaxed);
                winpaste_core::info!(">>> [HOOK] low-level hooks installed");
                start_hook_watchdog(
                    HOOK_THREAD_ID.load(Ordering::Relaxed),
                    WM_APP_REINSTALL_HOOKS,
                );

                let mut msg = MSG::default();
                while GetMessageW(&mut msg, None, 0, 0).as_bool() {
                    if msg.hwnd.0.is_null() && msg.message == WM_APP_REINSTALL_HOOKS {
                        // 先装新钩子再摘旧的,避免出现"谁都没在拦"的真空期
                        match SetWindowsHookExW(
                            WH_KEYBOARD_LL,
                            Some(keyboard_proc),
                            Some(h_instance),
                            0,
                        ) {
                            Ok(new_hook) => {
                                let old = HOOK_HANDLE.swap(new_hook.0 as _, Ordering::SeqCst);
                                if !old.is_null() {
                                    let _ = UnhookWindowsHookEx(HHOOK(old as _));
                                }
                                h_hook = new_hook;
                                winpaste_core::info!(">>> [HOOK] keyboard hook reinstalled");
                            }
                            Err(err) => winpaste_core::error!(
                                ">>> [HOOK] keyboard hook reinstall failed: {:?}",
                                err
                            ),
                        }
                        match SetWindowsHookExW(WH_MOUSE_LL, Some(mouse_proc), Some(h_instance), 0)
                        {
                            Ok(new_hook) => {
                                let old = HOOK_MOUSE_HANDLE.swap(new_hook.0 as _, Ordering::SeqCst);
                                if !old.is_null() {
                                    let _ = UnhookWindowsHookEx(HHOOK(old as _));
                                }
                                h_mouse_hook = new_hook;
                            }
                            Err(err) => winpaste_core::error!(
                                ">>> [HOOK] mouse hook reinstall failed: {:?}",
                                err
                            ),
                        }
                        crate::app::hooks::sync_modifier_state_from_os();
                        V_KEY_DOWN.store(false, Ordering::SeqCst);
                        HOOK_LAST_EVENT_TICK.store(GetTickCount(), Ordering::Relaxed);
                        continue;
                    }
                    let _ = TranslateMessage(&msg);
                    DispatchMessageW(&msg);
                }
                let _ = UnhookWindowsHookEx(h_hook);
                let _ = UnhookWindowsHookEx(h_mouse_hook);
                HOOK_HANDLE.store(null_mut(), Ordering::SeqCst);
                HOOK_MOUSE_HANDLE.store(null_mut(), Ordering::SeqCst);
            }
        })
        .expect("spawn win32-hooks thread");
}

/// 底层钩子看门狗。
///
/// Windows 会在钩子回调超时(LowLevelHooksTimeout)、休眠恢复、会话切换等场景下
/// **静默摘除** 低级钩子,而应用侧完全收不到通知。一旦被摘除:
///   - Win+V 不再被拦截/触发(系统剪贴板历史若关闭则表现为"Win+V 完全没反应")
///   - 面板导航键拦截失效
/// 这里每 30s 检查一次:如果线程已经有 60s 没收到任何钩子事件(鼠标移动也算),
/// 但期间用户确实产生过输入,则判定钩子已失效,给钩子线程发消息就地重装。
#[cfg(target_os = "windows")]
fn start_hook_watchdog(hook_thread_id: u32, reinstall_msg: u32) {
    std::thread::spawn(move || {
        use windows::Win32::Foundation::{LPARAM, WPARAM};
        use windows::Win32::System::SystemInformation::GetTickCount;
        use windows::Win32::UI::Input::KeyboardAndMouse::{GetLastInputInfo, LASTINPUTINFO};
        use windows::Win32::UI::WindowsAndMessaging::PostThreadMessageW;

        const STALE_MS: u32 = 60_000;
        loop {
            std::thread::sleep(std::time::Duration::from_secs(30));
            unsafe {
                let now = GetTickCount();
                let last_hook = HOOK_LAST_EVENT_TICK.load(Ordering::Relaxed);
                let since_hook = now.wrapping_sub(last_hook);
                if since_hook < STALE_MS {
                    continue;
                }

                let mut info = LASTINPUTINFO {
                    cbSize: std::mem::size_of::<LASTINPUTINFO>() as u32,
                    dwTime: 0,
                };
                if !GetLastInputInfo(&mut info).as_bool() {
                    continue;
                }
                let since_input = now.wrapping_sub(info.dwTime);
                // 输入发生在"钩子最后一次事件"之后,说明这些输入根本没经过我们的钩子。
                // (放宽到 5 分钟:钩子失联后用户往往敲几下就停下来了)
                if since_input < since_hook && since_input < 5 * STALE_MS {
                    winpaste_core::error!(
                        ">>> [HOOK] no hook events for {}ms but user input was {}ms ago; requesting reinstall",
                        since_hook, since_input
                    );
                    let _ = PostThreadMessageW(hook_thread_id, reinstall_msg, WPARAM(0), LPARAM(0));
                    // 避免短时间内重复请求(重装本身会刷新心跳)
                    HOOK_LAST_EVENT_TICK.store(now, Ordering::Relaxed);
                }
            }
        }
    });
}

pub(crate) fn normalize_shortcut_string(hk: &str) -> String {
    hk.replace("Win", "Super")
        .replace("Shift+!", "Shift+1")
        .replace("Shift+@", "Shift+2")
        .replace("Shift+#", "Shift+3")
        .replace("Shift+$", "Shift+4")
        .replace("Shift+%", "Shift+5")
        .replace("Shift+^", "Shift+6")
        .replace("Shift+&", "Shift+7")
        .replace("Shift+*", "Shift+8")
        .replace("Shift+(", "Shift+9")
        .replace("Shift+)", "Shift+0")
}

pub fn handle_global_shortcut(
    app: &AppHandle,
    shortcut: &winpaste_core::runtime::shortcut::Shortcut,
) {
    use winpaste_core::runtime::shortcut::Shortcut;
    let now = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap()
        .as_millis() as u64;
    let last = winpaste_core::global_state::LAST_GLOBAL_HOTKEY_TIMESTAMP
        .swap(now, std::sync::atomic::Ordering::Relaxed);
    if now.saturating_sub(last) < 300 {
        return;
    }

    let settings = app.state::<SettingsState>();

    if let Ok(main_s) = {
        let val = settings.main_hotkey.lock().unwrap().clone();
        normalize_shortcut_string(&val).parse::<Shortcut>()
    } {
        if shortcut == &main_s {
            toggle_window(app);
            return;
        }
    }

    #[cfg(feature = "clipboard")]
    if let Ok(seq_s) = {
        let val = settings.sequential_paste_hotkey.lock().unwrap().clone();
        normalize_shortcut_string(&val).parse::<Shortcut>()
    } {
        if shortcut == &seq_s {
            // 轻量模式 = 仅记录，不执行顺序粘贴
            if !crate::app::window_manager::is_lightweight(app) {
                let is_seq = settings.sequential_mode.load(Ordering::Relaxed);
                let has_items = {
                    let q_notification = app.state::<PasteQueue>().inner().0.lock().unwrap();
                    !q_notification.items.is_empty()
                };
                if is_seq || has_items {
                    winpaste_core::runtime::spawn({
                        let app = app.clone();
                        async move {
                            crate::services::paste_queue::paste_next_step(app).await;
                        }
                    });
                }
            }
        }
    }

    #[cfg(feature = "clipboard")]
    if let Ok(rich_s) = {
        let val = settings.rich_paste_hotkey.lock().unwrap().clone();
        normalize_shortcut_string(&val).parse::<Shortcut>()
    } {
        if shortcut == &rich_s {
            // 轻量模式 = 仅记录，不执行富文本粘贴
            if !crate::app::window_manager::is_lightweight(app) {
                crate::services::clipboard_ops::paste_latest_rich(app.clone());
            }
        }
    }

    if let Ok(search_s) = {
        let val = settings.search_hotkey.lock().unwrap().clone();
        normalize_shortcut_string(&val).parse::<Shortcut>()
    } {
        if shortcut == &search_s {
            toggle_window(app);
        }
    }

    #[cfg(feature = "screen-capture")]
    if let Ok(shot_s) = {
        let val = settings.screenshot_hotkey.lock().unwrap().clone();
        normalize_shortcut_string(&val).parse::<Shortcut>()
    } {
        if shortcut == &shot_s {
            crate::services::ipc::capture(app);
        }
    }

    #[cfg(feature = "screen-capture")]
    if let Ok(rec_s) = {
        let val = settings.record_hotkey.lock().unwrap().clone();
        normalize_shortcut_string(&val).parse::<Shortcut>()
    } {
        if shortcut == &rec_s {
            crate::services::ipc::record(app);
        }
    }

    #[cfg(feature = "screen-capture")]
    if let Ok(ocr_s) = {
        let val = settings.ocr_hotkey.lock().unwrap().clone();
        normalize_shortcut_string(&val).parse::<Shortcut>()
    } {
        if shortcut == &ocr_s {
            crate::services::ipc::capture_ocr(app);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::load_settings;
    use std::collections::HashMap;
    use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;

    struct FakeSettings(HashMap<String, String>);

    impl SettingsRepository for FakeSettings {
        fn set(&self, _key: &str, _value: &str) -> rusqlite::Result<()> {
            Ok(())
        }

        fn get(&self, key: &str) -> rusqlite::Result<Option<String>> {
            Ok(self.0.get(key).cloned())
        }

        fn get_all(&self) -> rusqlite::Result<HashMap<String, String>> {
            Ok(self.0.clone())
        }

        fn clear(&self) -> rusqlite::Result<()> {
            Ok(())
        }
    }

    #[test]
    fn startup_color_mode_reads_color_mode_setting() {
        let repo = FakeSettings(HashMap::from([(
            "app.color_mode".to_string(),
            "light".to_string(),
        )]));
        assert_eq!(load_settings(&repo).color_mode, "light");
    }

    #[test]
    fn startup_color_mode_defaults_to_dark() {
        let repo = FakeSettings(HashMap::new());
        assert_eq!(load_settings(&repo).color_mode, "dark");
    }
}
