//! Bridge between the Rust engine and the Go/mygo panel: the engine keeps the
//! hotkey, clipboard, database and paste injection; the panel only draws and
//! reports the picked entry. In the installed app both halves share one process,
//! while development builds can still attach a separate panel over loopback.

pub mod link;
pub mod proto;

use std::path::PathBuf;
use std::sync::atomic::{AtomicBool, Ordering};

use winpaste_core::runtime::AppHandle;

#[cfg(feature = "clipboard")]
use winpaste_infra::infrastructure::repository::clipboard_repo::ClipboardRepository;

use proto::{t as mt, Msg};

/// Panel size in DIPs; the UI draws at the same size, the engine places it.
const PANEL_W: i32 = 352;
const PANEL_H: i32 = 380;

static VISIBLE: AtomicBool = AtomicBool::new(false);
static STARTED: AtomicBool = AtomicBool::new(false);
static PORT: std::sync::atomic::AtomicU16 = std::sync::atomic::AtomicU16::new(0);
/// Pid of the panel process; the engine grants it foreground rights before each
/// show, since it is this process that owns the "recent input" credit.
static UI_PID: std::sync::atomic::AtomicU32 = std::sync::atomic::AtomicU32::new(0);
static LAST_SPAWN_MS: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
/// A hotkey asked for the panel while no UI was connected: the snapshot could
/// not be delivered, so the panel gets shown as soon as it reports `ready`.
static PENDING_SHOW: AtomicBool = AtomicBool::new(false);
/// False when the panel binary is missing: the engine then leaves Win+V
/// unbound instead of pretending a panel exists.
static AVAILABLE: AtomicBool = AtomicBool::new(true);
/// Previous `app.autostart_admin` value while a non-elevated toggle waits for
/// the host to restart as administrator. Restored if the user cancels UAC.
static PENDING_ADMIN_AUTOSTART_PREV: std::sync::Mutex<Option<String>> = std::sync::Mutex::new(None);

/// The mygo panel (ui/) owns the whole UI. When its binary is missing the
/// engine leaves Win+V unbound rather than pretending a panel exists.
pub fn enabled() -> bool {
    AVAILABLE.load(Ordering::Relaxed)
}

/// Start the link server (and a sidecar only in non-hosted mode). Idempotent.
pub fn start(app: &AppHandle) {
    if !enabled() || STARTED.swap(true, Ordering::SeqCst) {
        return;
    }
    // 面板二进制缺失时没有可用的界面进程，直接报错退出 IPC 初始化。
    // 外部 UI 模式（mygo dev）由 Go 侧自己提供进程，不需要 sidecar。
    if !external_ui() && !ui_exe(app).exists() {
        AVAILABLE.store(false, Ordering::SeqCst);
        winpaste_core::error!(">>> [IPC] panel binary missing; Win+V will stay unbound");
        return;
    }
    let handle = app.clone();
    let port = match link::spawn_link(move |msg| handle_msg(&handle, msg)) {
        Ok(port) => port,
        Err(e) => {
            winpaste_core::error!(">>> [IPC] cannot start link: {}", e);
            return;
        }
    };
    if cfg!(debug_assertions) || external_ui() {
        // Dev attach: `mygo dev` reads this to join the real engine instead of
        // drawing demo data. Hosted mode also publishes it so the Go host can
        // connect; a plain shipped app keeps the port private.
        let path = dev_addr_file();
        publish_dev_addr(&path, port);
    }
    if external_ui() {
        winpaste_core::info!(">>> [IPC] external UI mode; not spawning the sidecar");
        // A hosted engine has no tray or window of its own: once the UI goes
        // away it must not linger as an orphan process.
        if !winpaste_core::runtime::in_process_host() {
            let app = app.clone();
            winpaste_core::runtime::spawn(async move {
                let mut idle = 0;
                loop {
                    tokio::time::sleep(std::time::Duration::from_secs(5)).await;
                    if link::is_connected() {
                        idle = 0;
                    } else {
                        idle += 1;
                        if idle >= 12 {
                            winpaste_core::info!(">>> [IPC] no UI for 60s; hosted engine exits");
                            winpaste_core::global_state::EXIT_REQUESTED
                                .store(true, Ordering::Relaxed);
                            app.exit(0);
                            break;
                        }
                    }
                }
            });
        }
    } else {
        spawn_ui(app, port);
    }
    PORT.store(port, Ordering::SeqCst);

    // Dev self-check: no keyboard automation needed to see the panel end to end.
    if let Ok(mode) = std::env::var("WINPASTE_UI_SELFTEST") {
        let app = app.clone();
        winpaste_core::runtime::spawn(async move {
            tokio::time::sleep(std::time::Duration::from_millis(2500)).await;
            if mode == "settings" {
                open_settings(&app);
            } else {
                show(&app);
            }
            // 内存对比需要"面板关掉、进程空闲"的状态；设了 HIDE 才自动收起。
            if std::env::var("WINPASTE_UI_SELFTEST_HIDE").is_ok() {
                tokio::time::sleep(std::time::Duration::from_secs(3)).await;
                hide();
            }
        });
    }
}

/// Engines' side of the hotkey: show the panel, or hide it when already up.
pub fn toggle(app: &AppHandle) {
    if !enabled() {
        return;
    }
    winpaste_core::info!(
        ">>> [IPC] toggle (visible={}, connected={})",
        VISIBLE.load(Ordering::SeqCst),
        link::is_connected()
    );
    // A panel that died while visible (crash, mygo dev rebuild) must not turn
    // the next hotkey into a hide of nothing.
    if VISIBLE.load(Ordering::SeqCst) && link::is_connected() {
        hide();
        return;
    }
    show(app);
}

pub fn show(app: &AppHandle) {
    if !enabled() {
        return;
    }
    // 面板进程崩了/还没起来：拉起一个再显示，否则 Win+V 按下去毫无反应。
    if !link::is_connected() {
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_millis() as u64)
            .unwrap_or(0);
        let last = LAST_SPAWN_MS.load(Ordering::Relaxed);
        if !external_ui() && PORT.load(Ordering::Relaxed) != 0 && now.saturating_sub(last) > 5_000 {
            LAST_SPAWN_MS.store(now, Ordering::Relaxed);
            winpaste_core::info!(">>> [IPC] panel is not connected; starting it again");
            spawn_ui(app, PORT.load(Ordering::Relaxed));
        }
        // Nobody can receive the snapshot yet: remember the request and let the
        // UI's `ready` handler call back into show() once the link is up. Keep
        // VISIBLE false so the next hotkey does not turn into a no-op hide.
        PENDING_SHOW.store(true, Ordering::SeqCst);
        VISIBLE.store(false, Ordering::SeqCst);
        return;
    }

    // The panel process has no input credit of its own: hand it the right to
    // put itself in front, which only this process (the one that received the
    // hotkey) can grant.
    #[cfg(windows)]
    {
        let pid = UI_PID.load(Ordering::SeqCst);
        if pid != 0 {
            unsafe {
                use windows::Win32::UI::WindowsAndMessaging::AllowSetForegroundWindow;
                let _ = AllowSetForegroundWindow(pid);
            }
        }
    }

    // The panel takes the foreground once it shows (mygo panels do), so the
    // paste target has to be recorded now, before that happens.
    remember_foreground();

    let (x, y) = panel_position();
    let (pw, ph) = panel_size(app);
    let (items, total) = panel_items(app, 150, 0);

    // 存储用量：面板顶部那条警告与原版一致（超过 90% 才显示）。
    if let Some((count, limit, deletable)) = storage_usage(app) {
        link::send(Msg {
            t: mt::STORAGE.to_string(),
            total: count,
            x: limit,
            y: deletable,
            ..Default::default()
        });
    }

    winpaste_core::info!(
        ">>> [IPC] show at ({}, {}) with {} items (total {})",
        x,
        y,
        items.len(),
        total
    );
    link::send(Msg {
        t: mt::SHOW.to_string(),
        x,
        y,
        w: pw,
        h: ph,
        min_w: 250,
        min_h: 300,
        dark: is_dark(app),
        compact: is_compact(app),
        app_search: winpaste_infra::infrastructure::windows_api::apps::app_search_enabled(),
        clipboard: cfg!(feature = "clipboard"),
        screen_capture: cfg!(feature = "screen-capture"),
        queue: paste_queue_ids(app),
        items,
        total,
        ..Default::default()
    });
    VISIBLE.store(true, Ordering::SeqCst);

    // 缩略图由后台任务生成，第一次快照里还是占位：稍后补一次刷新，图片就位。
    #[cfg(target_os = "windows")]
    {
        let app_late = app.clone();
        winpaste_core::runtime::spawn(async move {
            tokio::time::sleep(std::time::Duration::from_millis(900)).await;
            refresh(&app_late);
        });
    }

    // 面板进程自己没有前台资格（热键是这个进程收到的），这里替它把窗口置前。
    // 面板创建窗口要到 IPC 处理之后，轮询几次而不是赌一个固定延时。
    #[cfg(windows)]
    winpaste_core::runtime::spawn(async move {
        let pid = UI_PID.load(Ordering::SeqCst);
        for _ in 0..12 {
            tokio::time::sleep(std::time::Duration::from_millis(100)).await;
            if focus_panel_window(pid) {
                return;
            }
        }
        winpaste_core::info!(
            ">>> [IPC] panel window not found for focusing (pid {})",
            pid
        );
    });
}

pub fn hide() {
    #[cfg(feature = "clipboard")]
    crate::app::commands::history_cmd::clear_image_caches();
    link::send(Msg {
        t: mt::HIDE.to_string(),
        ..Default::default()
    });
    VISIBLE.store(false, Ordering::SeqCst);
}

/// Take a screenshot: hide an unpinned panel, hand the UI process foreground
/// rights and ask it to open the selection overlay. The overlay owns capture
/// and editing; the engine only restores the paste target when it closes.
#[cfg(feature = "screen-capture")]
pub fn capture(app: &AppHandle) {
    open_capture(app, false, "");
}

/// Open the same overlay in recording mode (Enter starts a recording).
#[cfg(feature = "screen-capture")]
pub fn record(app: &AppHandle) {
    open_capture(app, true, "");
}

/// Direct OCR: open the selection overlay with the OCR quick action armed.
/// The overlay still owns the rectangle; the preset only decides what happens
/// when the drag ends.
#[cfg(feature = "screen-capture")]
pub fn capture_ocr(app: &AppHandle) {
    open_capture(app, false, "ocr");
}

#[cfg(feature = "screen-capture")]
fn open_capture(app: &AppHandle, record: bool, mode: &str) {
    if !enabled() {
        return;
    }
    // Chromium only builds its accessibility tree while a UIA client is
    // registered. Start that client when screen capture actually opens instead
    // of loading the whole UIA stack for the lifetime of an idle clipboard app.
    winpaste_infra::infrastructure::windows_ext::WindowExt::keep_uia_client();
    if !link::is_connected() {
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_millis() as u64)
            .unwrap_or(0);
        let last = LAST_SPAWN_MS.load(Ordering::Relaxed);
        if PORT.load(Ordering::Relaxed) != 0 && now.saturating_sub(last) > 5_000 {
            LAST_SPAWN_MS.store(now, Ordering::Relaxed);
            spawn_ui(app, PORT.load(Ordering::Relaxed));
        }
    }

    #[cfg(windows)]
    {
        let pid = UI_PID.load(Ordering::SeqCst);
        if pid != 0 {
            unsafe {
                use windows::Win32::UI::WindowsAndMessaging::AllowSetForegroundWindow;
                let _ = AllowSetForegroundWindow(pid);
            }
        }
    }

    if VISIBLE.load(Ordering::SeqCst) {
        // The panel is the foreground window; the tracker has the app the user
        // was in, so don't overwrite it with our own window.
        // A pinned panel stays visible so the screenshot can include it.
        if !crate::WINDOW_PINNED.load(Ordering::Relaxed) {
            hide();
        }
    } else {
        remember_foreground();
    }
    let t = if record { mt::RECORD } else { mt::CAPTURE };
    link::send(Msg {
        t: t.to_string(),
        mode: mode.to_string(),
        ..Default::default()
    });
}

/// Show the settings screen inside the panel process.
pub fn open_settings(app: &AppHandle) {
    if !enabled() {
        return;
    }
    // 设置视图已经画在 mygo 面板里：先弹出面板，再让它切到设置。
    show(app);
    link::send(Msg {
        t: "settings_view".to_string(),
        ..Default::default()
    });
}

/// Push a fresh snapshot while the panel is open (new clipboard entry, tag
/// change, pin).
pub fn refresh(app: &AppHandle) {
    if !enabled() || !VISIBLE.load(Ordering::SeqCst) {
        return;
    }
    let (items, total) = panel_items(app, 150, 0);
    link::send(Msg {
        t: mt::UPDATE.to_string(),
        items,
        total,
        compact: is_compact(app),
        app_search: winpaste_infra::infrastructure::windows_api::apps::app_search_enabled(),
        clipboard: cfg!(feature = "clipboard"),
        screen_capture: cfg!(feature = "screen-capture"),
        queue: paste_queue_ids(app),
        ..Default::default()
    });
}

/// Paste the Nth entry straight away (Ctrl+Shift+0-9), without opening the panel.
#[cfg(feature = "clipboard")]
pub fn paste_quick(app: &AppHandle, index: usize) {
    if !enabled() {
        return;
    }
    let (items, _) = crate::app::commands::history_cmd::panel_snapshot(app, index as i32 + 1, 0);
    let Some(item) = items.get(index).cloned() else {
        return;
    };
    if VISIBLE.load(Ordering::SeqCst) {
        // Hotkey pressed on the open panel: the paste target is still the
        // window remembered when the panel was shown, so don't overwrite it
        // with our own panel and take the panel down first.
        hide();
        let _ = crate::app::window_manager::restore_last_focus(app.clone());
    } else {
        remember_foreground();
    }
    let app = app.clone();
    winpaste_core::runtime::spawn(async move {
        paste_item(&app, item.id, false).await;
    });
}

/// 面板首屏/翻页数据；不含 clipboard feature 时固定为空。
#[cfg(feature = "clipboard")]
fn panel_items(app: &AppHandle, limit: i32, offset: i32) -> (Vec<proto::Item>, i32) {
    crate::app::commands::history_cmd::panel_snapshot(app, limit, offset)
}

#[cfg(not(feature = "clipboard"))]
fn panel_items(_app: &AppHandle, _limit: i32, _offset: i32) -> (Vec<proto::Item>, i32) {
    (Vec::new(), 0)
}

/// 让面板提示当前构建缺少某个编译期功能，而不是静默失败。
#[cfg(any(not(feature = "clipboard"), not(feature = "screen-capture")))]
fn unsupported(what: &str) {
    link::send(Msg {
        t: "toast".to_string(),
        text: format!("此构建未包含{what}功能"),
        ..Default::default()
    });
}

#[cfg(target_os = "windows")]
fn open_path(path: &str) -> bool {
    use windows::core::{HSTRING, PCWSTR};
    use windows::Win32::UI::Shell::ShellExecuteW;
    use windows::Win32::UI::WindowsAndMessaging::SW_SHOW;

    let operation = HSTRING::from("open");
    let file = HSTRING::from(path);
    let result = unsafe {
        ShellExecuteW(
            None,
            PCWSTR::from_raw(operation.as_ptr()),
            PCWSTR::from_raw(file.as_ptr()),
            None,
            None,
            SW_SHOW,
        )
    };
    if (result.0 as isize) <= 32 {
        link::send(Msg {
            t: "toast".to_string(),
            text: format!("无法打开：{}", path),
            ..Default::default()
        });
        false
    } else {
        true
    }
}

#[cfg(not(target_os = "windows"))]
fn open_path(_path: &str) -> bool {
    false
}

fn handle_msg(app: &AppHandle, msg: Msg) {
    #[allow(unused_imports)]
    use winpaste_infra::infrastructure::repository::sticky_repo::StickyRepository;
    match msg.t.as_str() {
        mt::READY => {
            if msg.pid != 0 {
                UI_PID.store(msg.pid, Ordering::SeqCst);
            }
            winpaste_core::info!(">>> [IPC] UI ready (pid {})", msg.pid);
            // 能力位先于 show/update 到达：宿主托盘和设置页据此隐藏不可用入口。
            link::send(Msg {
                t: "caps".to_string(),
                app_search: winpaste_infra::infrastructure::windows_api::apps::app_search_enabled(),
                clipboard: cfg!(feature = "clipboard"),
                screen_capture: cfg!(feature = "screen-capture"),
                ..Default::default()
            });
            // A hotkey pressed while the panel was down: deliver the snapshot
            // now that there is someone to receive it.
            if PENDING_SHOW.swap(false, Ordering::SeqCst) {
                show(app);
            } else {
                // A fresh UI process has its panel hidden; a VISIBLE flag left
                // over from the one that died would turn the next hotkey into a
                // hide of nothing.
                VISIBLE.store(false, Ordering::SeqCst);
            }
            if winpaste_core::global_state::WIN_V_TAKEOVER_PENDING.swap(false, Ordering::SeqCst)
                && !winpaste_core::global_state::WIN_V_VIA_HOTKEY.load(Ordering::SeqCst)
            {
                link::send(Msg {
                    t: "toast".to_string(),
                    text: "Win+V 接管中：正在后台自动重试；如长时间未生效请在设置中重启资源管理器"
                        .to_string(),
                    ..Default::default()
                });
            }
        }
        mt::HIDDEN => {
            VISIBLE.store(false, Ordering::SeqCst);
            #[cfg(feature = "clipboard")]
            crate::app::commands::history_cmd::clear_image_caches();
            // The panel hid itself (blur/escape); hand focus back to the app
            // the user was in.
            let _ = crate::app::window_manager::restore_last_focus(app.clone());
        }
        mt::PASTE => {
            #[cfg(feature = "clipboard")]
            {
                let app = app.clone();
                winpaste_core::runtime::spawn(async move {
                    paste_item(&app, msg.id, msg.mode.as_str() == "rich").await;
                });
            }
            #[cfg(not(feature = "clipboard"))]
            unsupported("剪贴板");
        }
        mt::COPY => {
            #[cfg(feature = "clipboard")]
            {
                let app = app.clone();
                winpaste_core::runtime::spawn(async move {
                    copy_item(&app, msg.id).await;
                });
            }
            #[cfg(not(feature = "clipboard"))]
            unsupported("剪贴板");
        }
        mt::PIN => {
            #[cfg(feature = "clipboard")]
            toggle_pin(app, msg.id);
            #[cfg(not(feature = "clipboard"))]
            unsupported("剪贴板");
        }
        mt::DELETE => {
            #[cfg(feature = "clipboard")]
            delete_items(app, &msg.ids, msg.id);
            #[cfg(not(feature = "clipboard"))]
            unsupported("剪贴板");
        }
        mt::PING => link::send(Msg {
            t: mt::PONG.to_string(),
            ..Default::default()
        }),
        // 托盘/单实例现在由 Go 宿主负责，这些消息让宿主复用引擎的显示路径。
        "hosted_toggle" => crate::app::window_manager::toggle_window(app),
        "hosted_show" => show(app),
        "hide" => hide(),
        "capture" => {
            #[cfg(feature = "screen-capture")]
            capture(app);
            #[cfg(not(feature = "screen-capture"))]
            unsupported("截屏");
        }
        "record" => {
            #[cfg(feature = "screen-capture")]
            record(app);
            #[cfg(not(feature = "screen-capture"))]
            unsupported("录屏");
        }
        "quit" => {
            #[cfg(feature = "clipboard")]
            {
                use winpaste_core::app_state::EncryptionQueueState;
                let _ = app.state::<EncryptionQueueState>().0.flush();
            }
            winpaste_core::global_state::EXIT_REQUESTED.store(true, Ordering::Relaxed);
            app.exit(0);
        }
        "shot_done" => {
            // The overlay closed: give the keyboard back to the app the user
            // was in so Ctrl+V lands there.
            let _ = crate::app::window_manager::restore_last_focus(app.clone());
        }
        // 录屏的采集与编码都在引擎里，UI 只发选框和按钮：
        // record_start 带物理屏幕矩形，其余是控制条上的三个动作。
        mt::RECORD_START => {
            #[cfg(feature = "screen-capture")]
            {
                let hwnd = msg.window_hwnd.parse::<u64>().unwrap_or(0);
                crate::services::recorder::start_with(crate::services::recorder::StartOpts {
                    x: msg.x,
                    y: msg.y,
                    w: msg.w,
                    h: msg.h,
                    hwnd,
                    window: msg.capture_mode == "window",
                    app: msg.app_name.clone(),
                    title: msg.window_title.clone(),
                    audio: msg.audio_mode.clone(),
                });
            }
            #[cfg(not(feature = "screen-capture"))]
            unsupported("录屏");
        }
        mt::RECORD_PAUSE => {
            #[cfg(feature = "screen-capture")]
            crate::services::recorder::toggle_pause();
            #[cfg(not(feature = "screen-capture"))]
            unsupported("录屏");
        }
        mt::RECORD_STOP => {
            #[cfg(feature = "screen-capture")]
            crate::services::recorder::stop_with(crate::services::recorder::StopOpts {
                save: true,
                format: msg.export_format.clone(),
                speed: msg.export_speed,
            });
            #[cfg(not(feature = "screen-capture"))]
            unsupported("录屏");
        }
        mt::RECORD_CANCEL => {
            #[cfg(feature = "screen-capture")]
            crate::services::recorder::stop(false);
            #[cfg(not(feature = "screen-capture"))]
            unsupported("录屏");
        }
        mt::RECORD_ANNOT => {
            #[cfg(feature = "screen-capture")]
            crate::services::recorder::set_annotation(
                std::path::PathBuf::from(&msg.annot_path),
                msg.annot_version,
            );
            #[cfg(not(feature = "screen-capture"))]
            unsupported("录屏");
        }
        // 本地 OCR / 二维码：UI 把渲染后的选区写成临时 PNG，只传路径。
        mt::OCR => {
            #[cfg(feature = "screen-capture")]
            {
                let path = if msg.path.is_empty() {
                    msg.q.clone()
                } else {
                    msg.path.clone()
                };
                crate::services::ocr::spawn_recognize(
                    std::path::PathBuf::from(path),
                    msg.lang.clone(),
                    msg.seq,
                );
            }
            #[cfg(not(feature = "screen-capture"))]
            unsupported("OCR");
        }
        mt::OCR_LANGS => {
            #[cfg(feature = "screen-capture")]
            {
                let langs = crate::services::ocr::available_languages()
                    .into_iter()
                    .map(|l| l.tag)
                    .collect();
                link::send(Msg {
                    t: mt::OCR_LANGS.to_string(),
                    langs,
                    ..Default::default()
                });
            }
            #[cfg(not(feature = "screen-capture"))]
            link::send(Msg {
                t: mt::OCR_LANGS.to_string(),
                langs: Vec::new(),
                ..Default::default()
            });
        }
        mt::QR => {
            #[cfg(feature = "screen-capture")]
            {
                let path = if msg.path.is_empty() {
                    msg.q.clone()
                } else {
                    msg.path.clone()
                };
                crate::services::ocr::spawn_decode_qr(std::path::PathBuf::from(path), msg.seq);
            }
            #[cfg(not(feature = "screen-capture"))]
            unsupported("二维码识别");
        }
        // 长截图：后台探测光标下的 UIA 可滚动容器，只做提示。
        mt::UIA_SCROLL => {
            #[cfg(feature = "screen-capture")]
            {
                winpaste_infra::infrastructure::windows_ext::WindowExt::keep_uia_client();
                let (x, y) = (msg.x, msg.y);
                std::thread::spawn(move || {
                    let label =
                        winpaste_infra::infrastructure::windows_ext::WindowExt::scroll_container_at(
                            x, y,
                        );
                    let mut reply = Msg {
                        t: mt::UIA_SCROLL_RESULT.to_string(),
                        ..Default::default()
                    };
                    if let Some(name) = label {
                        reply.text = format!("已识别可滚动容器：{name}");
                    }
                    link::send(reply);
                });
            }
        }
        // 截图悬停：返回光标下最具体的 UIA 控件（Chrome / VS Code 等自绘界面）。
        mt::UIA_ELEMENT => {
            #[cfg(feature = "screen-capture")]
            {
                winpaste_infra::infrastructure::windows_ext::WindowExt::keep_uia_client();
                let (x, y, seq) = (msg.x, msg.y, msg.seq);
                let hwnd = msg.window_hwnd.trim().parse::<isize>().unwrap_or(0);
                std::thread::spawn(move || {
                    let hit = winpaste_infra::infrastructure::windows_ext::WindowExt::element_at(
                        hwnd, x, y,
                    );
                    let mut reply = Msg {
                        t: mt::UIA_ELEMENT_RESULT.to_string(),
                        seq,
                        ..Default::default()
                    };
                    if let Some(e) = hit {
                        reply.x = e.x;
                        reply.y = e.y;
                        reply.w = e.w;
                        reply.h = e.h;
                        reply.text = e.name;
                        reply.class = e.class;
                        reply.role = e.role;
                    }
                    link::send(reply);
                });
            }
        }
        // 面板上的齿轮按钮：设置视图现在在 UI 进程里，由它拉取设置。
        "settings" => open_settings(app),
        "get_settings" => {
            push_settings(app, "settings");
        }
        "set" => {
            // 快捷键先测再存：注册失败只写日志的话，用户看到新键、实际
            // 还是旧键（或者两个都没有）。测试失败就把旧快照推回去。
            if is_engine_hotkey_key(&msg.key) && !msg.value.is_empty() {
                use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;
                let stored = app
                    .state::<winpaste_infra::database::DbState>()
                    .settings_repo
                    .get(&msg.key)
                    .ok()
                    .flatten()
                    .unwrap_or_default();
                if !hotkey_values_match(&msg.value, &stored) {
                    if let Err(e) = crate::app::commands::hotkey_cmd::test_hotkey_available(
                        app.clone(),
                        msg.value.clone(),
                    ) {
                        winpaste_core::error!(">>> [IPC] hotkey {} rejected: {}", msg.value, e);
                        link::send(Msg {
                            t: "toast".to_string(),
                            text: format!("{}", e),
                            ..Default::default()
                        });
                        push_settings(app, "settings");
                        return;
                    }
                }
            }
            let prev_admin_autostart = if msg.key == "app.autostart_admin" {
                use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;
                Some(
                    app.state::<winpaste_infra::database::DbState>()
                        .settings_repo
                        .get("app.autostart_admin")
                        .ok()
                        .flatten()
                        .unwrap_or_else(|| "false".to_string()),
                )
            } else {
                None
            };
            // 与原前端同一条路径：更新运行时状态并写库。
            let r = crate::app::commands::settings_cmd::save_setting(
                app.state::<winpaste_infra::database::DbState>(),
                app.state::<winpaste_core::app_state::SettingsState>(),
                msg.key.clone(),
                msg.value.clone(),
            );
            winpaste_core::info!(">>> [IPC] set {} = {}", msg.key, msg.value);
            if let Err(e) = r {
                winpaste_core::error!(">>> [IPC] set {} failed: {}", msg.key, e);
                // 写库失败：把面板上的乐观更新拉回真实值。
                link::send(Msg {
                    t: "toast".to_string(),
                    text: "设置保存失败".to_string(),
                    ..Default::default()
                });
                push_settings(app, "settings");
                return;
            }
            if let Some(prev) = prev_admin_autostart {
                use crate::app::commands::system_cmd;
                use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;
                if prev != msg.value {
                    if system_cmd::check_is_admin() {
                        if let Err(e) = system_cmd::set_autostart_admin(msg.value == "true") {
                            winpaste_core::error!(">>> [IPC] admin autostart update failed: {}", e);
                            // 提权状态下任务计划没改成功：把设置页恢复成真实任务状态。
                            let db = app.state::<winpaste_infra::database::DbState>();
                            let _ = db.settings_repo.set("app.autostart_admin", &prev);
                            link::send(Msg {
                                t: "toast".to_string(),
                                text: format!("{}", e),
                                ..Default::default()
                            });
                            push_settings(app, "settings");
                            return;
                        }
                    } else {
                        // 未提权只保存意图；提权重启后由启动流程落地任务计划。
                        if let Ok(mut guard) = PENDING_ADMIN_AUTOSTART_PREV.lock() {
                            *guard = Some(prev);
                        }
                        push_settings(app, "settings_changed");
                        restart_host("admin");
                        return;
                    }
                }
            }
            apply_setting_side_effects(app, &msg.key, &msg.value);
            // 运行时消费方（截图/录屏/托盘/鼠标穿透快捷键）都在 UI 进程里，
            // 只写库不推送的话要等下次启动才生效。这里回推一份快照；
            // `settings_changed` 让 UI 合并后重配，不重建设置页控件（拖动
            // 滑杆时不会被一次次刷新打断）。
            push_settings(app, "settings_changed");
        }
        "browse_search" => {
            // 原版：列表为空时回车用 Bing 搜索关键词。
            let q = msg.q.clone();
            winpaste_core::runtime::spawn(async move {
                let url = format!("https://www.bing.com/search?q={}", urlencode(&q));
                if open_path(&url) {
                    hide();
                }
            });
        }
        "launch_app" => {
            let path = msg.q.clone();
            if path.is_empty() {
                return;
            }
            #[cfg(feature = "app-search")]
            winpaste_core::runtime::spawn(async move {
                if let Err(e) =
                    winpaste_infra::infrastructure::windows_api::apps::launch_app(path).await
                {
                    winpaste_core::error!(">>> [IPC] launch_app failed: {}", e);
                    link::send(Msg {
                        t: "toast".to_string(),
                        text: format!("启动应用失败：{}", e),
                        ..Default::default()
                    });
                } else {
                    hide();
                }
            });
            #[cfg(not(feature = "app-search"))]
            if open_path(&path) {
                hide();
            }
        }
        "open_url" => {
            // 设置页页脚的检查更新 / GitHub。只放行 http(s)，避免被当成
            // 任意 shell 命令执行。
            let url = msg.q.clone();
            if url.starts_with("https://") || url.starts_with("http://") {
                winpaste_core::runtime::spawn(async move {
                    let _ = open_path(&url);
                });
            }
        }
        "restart_admin" => {
            restart_host("admin");
        }
        "admin_restart_cancelled" => {
            // 用户取消了 UAC：撤销刚才为提权重启保存的意图。
            let prev = PENDING_ADMIN_AUTOSTART_PREV
                .lock()
                .ok()
                .and_then(|mut guard| guard.take());
            if let Some(prev) = prev {
                use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;
                let db = app.state::<winpaste_infra::database::DbState>();
                let _ = db.settings_repo.set("app.autostart_admin", &prev);
                push_settings(app, "settings");
            }
        }
        "restart_explorer" => {
            if let Err(e) = crate::app::commands::system_cmd::restart_explorer() {
                winpaste_core::error!(">>> [IPC] restart_explorer failed: {}", e);
            }
        }
        "toast" => {
            // UI-local errors (screenshot/recorder/pin failures) take the same
            // message type as engine toasts; bounce them back to the panel.
            link::send(Msg {
                t: "toast".to_string(),
                text: msg.text.clone(),
                ..Default::default()
            });
        }
        "reset_settings" => {
            if let Err(e) = crate::app::commands::settings_cmd::reset_settings(
                app.clone(),
                app.state(),
                app.state(),
            ) {
                winpaste_core::error!(">>> [IPC] reset_settings failed: {}", e);
            }
            // 原版重置后先刷新快照再重启；这里同样把新快照推给面板。
            handle_msg(
                app,
                Msg {
                    t: "get_settings".to_string(),
                    ..Default::default()
                },
            );
            winpaste_core::runtime::spawn(async move {
                tokio::time::sleep(std::time::Duration::from_millis(500)).await;
                restart_host("");
            });
        }
        "get_tags" => push_tags(app),
        "get_tag_items" => {
            // 标签管理页正文：按标签取条目，转换后推 tag_items。
            #[cfg(feature = "clipboard")]
            {
                let app = app.clone();
                let tag = msg.q.clone();
                winpaste_core::runtime::spawn(async move { push_tag_items(&app, tag).await });
            }
            #[cfg(not(feature = "clipboard"))]
            link::send(Msg {
                t: "tag_items".to_string(),
                ..Default::default()
            });
        }
        "get_apps" => {
            // 默认打开程序弹窗：已安装应用 + 该类型文件的关联应用。
            let ext = msg.q.clone();
            winpaste_core::runtime::spawn(async move {
                // 应用扫描模块只在 app-search feature 下编译；没有它时
                // 弹窗仍可用「浏览文件」选择可执行文件。
                #[cfg(feature = "app-search")]
                let (apps, related) = {
                    use winpaste_infra::infrastructure::windows_api::apps as appscan;
                    let installed = appscan::scan_installed_apps()
                        .await
                        .unwrap_or_default()
                        .into_iter()
                        .map(|a| proto::AppInfo {
                            name: a.name,
                            path: a.path,
                        })
                        .collect();
                    let related = if ext.is_empty() {
                        Vec::new()
                    } else {
                        appscan::get_associated_apps(ext)
                            .await
                            .unwrap_or_default()
                            .into_iter()
                            .map(|a| proto::AppInfo {
                                name: a.name,
                                path: a.path,
                            })
                            .collect()
                    };
                    (installed, related)
                };
                #[cfg(not(feature = "app-search"))]
                let (apps, related): (Vec<proto::AppInfo>, Vec<proto::AppInfo>) = {
                    let _ = ext;
                    (Vec::new(), Vec::new())
                };
                link::send(Msg {
                    t: proto::t::APPS.to_string(),
                    apps,
                    related,
                    ..Default::default()
                });
            });
        }
        "add_manual_item" => {
            // 标签页的“新建条目”：引擎按现有管线落库，成功后刷新该标签列表。
            #[cfg(feature = "clipboard")]
            {
                let app = app.clone();
                let content = msg.q.clone();
                let tags = msg.tags.clone();
                winpaste_core::runtime::spawn(async move {
                    match crate::app::commands::clipboard_cmd::add_manual_item(
                        app.clone(),
                        app.state(),
                        content,
                        "text".to_string(),
                        tags.clone(),
                    )
                    .await
                    {
                        Ok(_) => {
                            if let Some(tag) = tags.first() {
                                push_tag_items(&app, tag.clone()).await;
                            }
                            refresh(&app);
                        }
                        Err(e) => {
                            winpaste_core::error!(">>> [IPC] add_manual_item failed: {}", e)
                        }
                    }
                });
            }
            #[cfg(not(feature = "clipboard"))]
            unsupported("剪贴板");
        }
        "update_item" => {
            // 标签页“编辑条目”：Q 是新内容，Tags[0] 是当前标签（用于回推列表）。
            #[cfg(feature = "clipboard")]
            {
                let app = app.clone();
                let id = msg.id;
                let content = msg.q.clone();
                let tag = msg.tags.first().cloned().unwrap_or_default();
                winpaste_core::runtime::spawn(async move {
                    match crate::app::commands::clipboard_cmd::update_item_content(
                        app.clone(),
                        app.state(),
                        app.state::<winpaste_core::app_state::SessionHistory>(),
                        id,
                        content,
                    )
                    .await
                    {
                        Ok(()) => {
                            if !tag.is_empty() {
                                push_tag_items(&app, tag).await;
                            }
                            refresh(&app);
                        }
                        Err(e) => {
                            winpaste_core::error!(">>> [IPC] update_item failed: {}", e)
                        }
                    }
                });
            }
            #[cfg(not(feature = "clipboard"))]
            unsupported("剪贴板");
        }
        "get_cleanup" => {
            // 清理模式：最旧的、未置顶且无标签的记录。
            #[cfg(feature = "clipboard")]
            {
                let app = app.clone();
                winpaste_core::runtime::spawn(async move {
                    match crate::app::commands::history_cmd::get_cleanup_candidates(app.state())
                        .await
                    {
                        Ok(entries) => {
                            let items =
                                crate::app::commands::history_cmd::entries_to_items(entries);
                            link::send(Msg {
                                t: "cleanup_items".to_string(),
                                items,
                                ..Default::default()
                            });
                        }
                        Err(e) => winpaste_core::error!(">>> [IPC] get_cleanup failed: {}", e),
                    }
                });
            }
            #[cfg(not(feature = "clipboard"))]
            link::send(Msg {
                t: "cleanup_items".to_string(),
                ..Default::default()
            });
        }
        "pin_window" => {
            // 顶栏图钉：面板失焦时是否保持打开。
            let pinned = msg.value == "true";
            crate::WINDOW_PINNED.store(pinned, Ordering::Relaxed);
            use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;
            let state = app.state::<winpaste_infra::database::DbState>();
            let _ = state.settings_repo.set("app.window_pinned", &msg.value);
        }
        "sticky_list" => push_stickies(app),
        "sticky_create" => {
            // 从剪贴板条目创建便签：内容在引擎这边取，UI 只传 id。
            let state = app.state::<winpaste_infra::database::DbState>();
            let entry = {
                let Ok(conn) = state.conn.lock() else { return };
                state
                    .repo
                    .get_entry_by_id_with_conn(&conn, msg.id)
                    .ok()
                    .flatten()
            };
            if let Some(entry) = entry {
                let created = crate::app::commands::sticky_cmd::create_sticky(
                    app.state(),
                    entry.content,
                    entry.content_type,
                    msg.x,
                    msg.y,
                    260,
                    200,
                );
                match created {
                    Ok(s) => link::send(Msg {
                        t: "sticky".to_string(),
                        sticky: Some(to_sticky(s)),
                        ..Default::default()
                    }),
                    Err(e) => winpaste_core::error!(">>> [IPC] sticky_create failed: {}", e),
                }
            }
        }
        "sticky_move" => {
            let state = app.state::<winpaste_infra::database::DbState>();
            let _ = state.sticky_repo.update_position(msg.id, msg.x, msg.y);
        }
        "sticky_close" => {
            let state = app.state::<winpaste_infra::database::DbState>();
            let _ = state.sticky_repo.delete(msg.id);
        }
        "sticky_edit" => {
            let state = app.state::<winpaste_infra::database::DbState>();
            let _ = state.sticky_repo.update_content(msg.id, &msg.value);
        }
        "sticky_resize" => {
            let state = app.state::<winpaste_infra::database::DbState>();
            let _ = state.sticky_repo.update_size(msg.id, msg.w, msg.h);
        }
        "resize" => {
            // 面板调整大小：存起来，下次弹出用同一尺寸。
            use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;
            let state = app.state::<winpaste_infra::database::DbState>();
            let _ = state
                .settings_repo
                .set("app.window_width", &msg.w.to_string());
            let _ = state
                .settings_repo
                .set("app.window_height", &msg.h.to_string());
        }
        "load_more" => {
            // 翻页：x 是当前已加载的条数，作为 offset。
            let (items, _) = panel_items(app, 150, msg.x);
            link::send(Msg {
                t: mt::UPDATE.to_string(),
                items,
                append: true,
                compact: is_compact(app),
                queue: paste_queue_ids(app),
                ..Default::default()
            });
        }
        "open_data_folder" => {
            let _ = crate::app::commands::system_cmd::open_data_folder(app.state());
        }
        "clear_history" => {
            #[cfg(feature = "clipboard")]
            {
                let _ = crate::app::commands::history_cmd::clear_clipboard_history(
                    app.state(),
                    app.state(),
                    app.state(),
                );
                refresh(app);
            }
            #[cfg(not(feature = "clipboard"))]
            unsupported("剪贴板");
        }
        "clear_invalid" => {
            #[cfg(feature = "clipboard")]
            {
                let _ = crate::app::commands::history_cmd::clear_invalid_file_entries(
                    app.state(),
                    app.state(),
                    app.state(),
                );
                refresh(app);
            }
            #[cfg(not(feature = "clipboard"))]
            unsupported("剪贴板");
        }
        "choose_data_path" => {
            if let Some(path) = winpaste_core::runtime::pick_folder() {
                let p = path.to_string_lossy().to_string();
                match crate::app::commands::system_cmd::set_data_path(app.clone(), p) {
                    Ok(()) => {
                        // 与原版一致：迁完数据目录就重启。
                        restart_host("");
                    }
                    Err(e) => winpaste_core::error!(">>> [IPC] set_data_path failed: {}", e),
                }
            }
        }
        "reorder" => {
            // 置顶拖拽排序：ids 是新的先后顺序，pinned_order 按位次写入。
            use winpaste_infra::infrastructure::repository::clipboard_repo::ClipboardRepository;
            let state = app.state::<winpaste_infra::database::DbState>();
            let orders: Vec<(i64, i64)> = msg
                .ids
                .iter()
                .enumerate()
                .map(|(i, id)| (*id, i as i64))
                .collect();
            if let Err(e) = state.repo.update_pinned_order(orders) {
                winpaste_core::error!(">>> [IPC] reorder failed: {}", e);
            }
            refresh(app);
        }
        "tag_create" => {
            use winpaste_infra::infrastructure::repository::tag_repo::TagRepository;
            let state = app.state::<winpaste_infra::database::DbState>();
            if let Err(e) = state.tag_repo.create(&msg.q) {
                winpaste_core::error!(">>> [IPC] tag_create {} failed: {}", msg.q, e);
            }
            push_tags(app);
        }
        "tag_rename" => {
            #[cfg(feature = "clipboard")]
            {
                let _ = crate::app::commands::history_cmd::rename_tag_globally(
                    app.state(),
                    app.state(),
                    msg.q.clone(),
                    msg.value.clone(),
                );
                refresh(app);
            }
            push_tags(app);
        }
        "tag_delete" => {
            #[cfg(feature = "clipboard")]
            {
                let _ = crate::app::commands::history_cmd::delete_tag_from_all(
                    app.state(),
                    app.state(),
                    app.state(),
                    msg.q.clone(),
                );
                refresh(app);
            }
            push_tags(app);
        }
        "tag_color" => {
            use winpaste_infra::infrastructure::repository::tag_repo::TagRepository;
            let state = app.state::<winpaste_infra::database::DbState>();
            let color = if msg.value.is_empty() {
                None
            } else {
                Some(msg.value.clone())
            };
            let _ = state.tag_repo.set_color(&msg.q, color);
            push_tags(app);
        }
        mt::OPEN => {
            if msg.id == 0 {
                if !msg.q.is_empty() && open_path(&msg.q) {
                    hide();
                }
                return;
            }
            #[cfg(feature = "clipboard")]
            {
                let app = app.clone();
                winpaste_core::runtime::spawn(async move {
                    let kind = {
                        let state = app.state::<winpaste_infra::database::DbState>();
                        let Ok(conn) = state.conn.lock() else { return };
                        match state.repo.get_entry_by_id_with_conn(&conn, msg.id) {
                            Ok(Some(e)) => e.content_type,
                            _ => return,
                        }
                    };
                    let (id, content) = (msg.id, String::new());
                    let state = app.state::<winpaste_infra::database::DbState>();
                    if let Err(e) = crate::services::content_handler::open_content(
                        app.clone(),
                        state,
                        id,
                        content,
                        kind,
                    )
                    .await
                    {
                        winpaste_core::error!(">>> [IPC] open {} failed: {}", msg.id, e);
                    }
                });
            }
            #[cfg(not(feature = "clipboard"))]
            unsupported("剪贴板");
        }
        mt::TAGS => {
            use winpaste_infra::infrastructure::repository::tag_repo::TagRepository;
            let state = app.state::<winpaste_infra::database::DbState>();
            match state.tag_repo.update_entry_tags(msg.id, msg.tags.clone()) {
                Ok(()) => refresh(app),
                Err(e) => winpaste_core::error!(">>> [IPC] tags {} failed: {}", msg.id, e),
            }
        }
        mt::SEARCH => {
            let app = app.clone();
            winpaste_core::runtime::spawn(async move {
                let items: Vec<proto::Item> = match msg.mode.as_str() {
                    "apps" => {
                        #[cfg(feature = "app-search")]
                        {
                            use winpaste_infra::infrastructure::windows_api::apps as appscan;

                            let keyword = msg.q.trim().to_string();
                            let apps = if keyword.is_empty() {
                                appscan::scan_installed_apps().await
                            } else {
                                appscan::search_apps(keyword, Some(200)).await
                            }
                            .unwrap_or_default();
                            winpaste_core::runtime::spawn_blocking(move || {
                                apps.into_iter()
                                    .map(|a| proto::Item {
                                        id: 0,
                                        kind: "app".to_string(),
                                        preview: a.name,
                                        path: a.path.clone(),
                                        app_icon: appscan::get_executable_icon(a.path)
                                            .ok()
                                            .flatten()
                                            .unwrap_or_default(),
                                        ..Default::default()
                                    })
                                    .collect()
                            })
                            .await
                            .unwrap_or_default()
                        }
                        #[cfg(not(feature = "app-search"))]
                        Vec::new()
                    }
                    "files" => {
                        let keyword = msg.q.trim().to_string();
                        if keyword.is_empty() {
                            Vec::new()
                        } else {
                            // Everything 的进程间调用是同步的，别占着 async worker。
                            winpaste_core::runtime::spawn_blocking(move || {
                            winpaste_infra::infrastructure::windows_api::everything_search::search_files(&keyword, 50)
                                .unwrap_or_default()
                                .into_iter()
                                .map(|f| proto::Item {
                                    id: 0,
                                    kind: if f.is_folder { "folder".to_string() } else { "file".to_string() },
                                    preview: f.name,
                                    path: f.full_path,
                                    ..Default::default()
                                })
                                .collect()
                        })
                        .await
                        .unwrap_or_default()
                        }
                    }
                    _ => {
                        #[cfg(feature = "clipboard")]
                        {
                            use crate::app::commands::history_cmd::{
                                entries_to_items, search_clipboard_history,
                            };
                            let q = msg.q.clone();
                            // "tag:xxx" 只搜标签，与原版 useFilteredHistory 一致；
                            // 其余走全库 SQL 搜索，而不是只过滤首屏那 150 条。
                            if let Some(tag) = q.strip_prefix("tag:") {
                                use winpaste_infra::infrastructure::repository::tag_repo::TagRepository;
                                let state = app.state::<winpaste_infra::database::DbState>();
                                let entries = state
                                    .tag_repo
                                    .get_entries_by_tag(tag.trim())
                                    .unwrap_or_default();
                                entries_to_items(entries)
                            } else {
                                match search_clipboard_history(app.state(), app.state(), q, 200)
                                    .await
                                {
                                    Ok(entries) => entries_to_items(entries),
                                    Err(e) => {
                                        winpaste_core::error!(">>> [IPC] search failed: {}", e);
                                        Vec::new()
                                    }
                                }
                            }
                        }
                        #[cfg(not(feature = "clipboard"))]
                        {
                            let _ = &app;
                            Vec::new()
                        }
                    }
                };
                let total = items.len() as i32;
                link::send(Msg {
                    t: mt::UPDATE.to_string(),
                    items,
                    total,
                    seq: msg.seq,
                    compact: is_compact(&app),
                    queue: paste_queue_ids(&app),
                    ..Default::default()
                });
            });
        }
        other => winpaste_core::info!(">>> [IPC] unhandled message: {}", other),
    }
}

/// Close the panel after a paste/copy attempt, successful or not.
///
/// The panel hides itself as soon as it sends `paste`, but the engine is the
/// one that knows whether the entry still exists. Every exit path must send
/// `pasted` and clear VISIBLE, otherwise a deleted entry leaves the panel in a
/// "still open" state where the next hotkey turns into a hide of nothing.
#[cfg(feature = "clipboard")]
fn finish_paste() {
    let _ = link::send(Msg {
        t: mt::PASTED.to_string(),
        ..Default::default()
    });
    // 图钉开着时面板留在屏幕上，可见状态也必须留着，否则下一次 Win+V
    // 会走 show 而不是 hide。
    if !crate::WINDOW_PINNED.load(Ordering::Relaxed) {
        VISIBLE.store(false, Ordering::SeqCst);
        crate::app::commands::history_cmd::clear_image_caches();
    }
}

#[cfg(feature = "clipboard")]
async fn paste_item(app: &AppHandle, id: i64, rich: bool) {
    let state = app.state::<winpaste_infra::database::DbState>();
    let session = app.state::<winpaste_core::app_state::SessionHistory>();

    let entry = {
        let Ok(conn) = state.conn.lock() else {
            finish_paste();
            return;
        };
        match state.repo.get_entry_by_id_with_conn(&conn, id) {
            Ok(Some(entry)) => entry,
            Ok(None) => {
                winpaste_core::info!(">>> [IPC] paste: entry {} is gone", id);
                finish_paste();
                return;
            }
            Err(e) => {
                winpaste_core::error!(">>> [IPC] paste: cannot read entry {}: {}", id, e);
                finish_paste();
                return;
            }
        }
    };

    let content_type = if rich && entry.html_content.is_some() {
        "rich_text".to_string()
    } else {
        entry.content_type.clone()
    };

    if let Err(e) = crate::services::clipboard_ops::copy_to_clipboard(
        app.clone(),
        state,
        session,
        entry.content,
        content_type,
        true, // paste
        id,
        false,
        None,
        None,
    )
    .await
    {
        winpaste_core::error!(">>> [IPC] paste failed for {}: {}", id, e);
    }
    // 面板已经自己藏起来了：下次 Win+V 必须走 show 而不是 hide。
    finish_paste();
}

/// Copy an entry without pasting it, then close the panel.
#[cfg(feature = "clipboard")]
async fn copy_item(app: &AppHandle, id: i64) {
    let state = app.state::<winpaste_infra::database::DbState>();
    let session = app.state::<winpaste_core::app_state::SessionHistory>();
    let entry = {
        let Ok(conn) = state.conn.lock() else {
            finish_paste();
            return;
        };
        match state.repo.get_entry_by_id_with_conn(&conn, id) {
            Ok(Some(entry)) => entry,
            Ok(None) => {
                winpaste_core::info!(">>> [IPC] copy: entry {} is gone", id);
                finish_paste();
                return;
            }
            Err(e) => {
                winpaste_core::error!(">>> [IPC] copy: cannot read entry {}: {}", id, e);
                finish_paste();
                return;
            }
        }
    };
    if let Err(e) = crate::services::clipboard_ops::copy_to_clipboard(
        app.clone(),
        state,
        session,
        entry.content,
        entry.content_type.clone(),
        false, // copy only
        id,
        false,
        None,
        None,
    )
    .await
    {
        winpaste_core::error!(">>> [IPC] copy failed for {}: {}", id, e);
    }
    finish_paste();
}

fn to_sticky(s: winpaste_core::domain::sticky::StickyEntry) -> proto::Sticky {
    proto::Sticky {
        id: s.id,
        content: s.content,
        kind: s.content_type,
        x: s.x,
        y: s.y,
        w: s.width,
        h: s.height,
        top: s.always_on_top,
    }
}

/// 启动时恢复桌面便签。
fn push_stickies(app: &AppHandle) {
    use winpaste_infra::infrastructure::repository::sticky_repo::StickyRepository;
    let state = app.state::<winpaste_infra::database::DbState>();
    let list = state
        .sticky_repo
        .get_all()
        .unwrap_or_default()
        .into_iter()
        .map(to_sticky)
        .collect();
    link::send(Msg {
        t: "stickies".to_string(),
        stickies: list,
        ..Default::default()
    });
}

/// 标签管理视图的数据：标签 → 条目数，以及自定义颜色。
fn push_tags(app: &AppHandle) {
    use winpaste_infra::infrastructure::repository::tag_repo::TagRepository;
    let state = app.state::<winpaste_infra::database::DbState>();
    let info = state.tag_repo.get_all_with_counts().unwrap_or_default();
    let colors = state.tag_repo.get_colors().unwrap_or_default();
    link::send(Msg {
        t: "tags".to_string(),
        tags_info: info,
        tag_colors: colors,
        ..Default::default()
    });
}

/// 标签管理页正文：取某个标签下的条目并推给面板。
#[cfg(feature = "clipboard")]
async fn push_tag_items(app: &AppHandle, tag: String) {
    match crate::app::commands::history_cmd::get_tag_items(app.state(), tag).await {
        Ok(entries) => {
            let items = crate::app::commands::history_cmd::entries_to_items(entries);
            link::send(Msg {
                t: "tag_items".to_string(),
                items,
                ..Default::default()
            });
        }
        Err(e) => winpaste_core::error!(">>> [IPC] get_tag_items failed: {}", e),
    }
}

/// 顺序粘贴队列的当前内容（空表示不在队列模式）。
fn paste_queue_ids(app: &AppHandle) -> Vec<i64> {
    app.try_state::<winpaste_core::app_state::PasteQueue>()
        .and_then(|q| q.0.lock().ok().map(|s| s.items.iter().copied().collect()))
        .unwrap_or_default()
}

/// 供 browse_search 用：查询串按 URL 规则转义（不做文本编码，仅 ASCII 安全）。
fn urlencode(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for b in s.as_bytes() {
        match b {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => {
                out.push(*b as char)
            }
            b' ' => out.push('+'),
            _ => out.push_str(&format!("%{:02X}", b)),
        }
    }
    out
}

/// 面板尺寸：用户调整过的存在 app.window_width/height 里。
fn panel_size(app: &AppHandle) -> (i32, i32) {
    use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;
    let read = |k: &str, def: i32| {
        app.try_state::<winpaste_infra::database::DbState>()
            .and_then(|s| s.settings_repo.get(k).ok().flatten())
            .and_then(|v| v.parse::<i32>().ok())
            .filter(|v| *v >= 200 && *v <= 4000)
            .unwrap_or(def)
    };
    (
        read("app.window_width", PANEL_W),
        read("app.window_height", PANEL_H),
    )
}

/// 面板的紧凑模式（app.compact_mode），跟随设置即时生效。
fn is_compact(app: &AppHandle) -> bool {
    use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;
    app.try_state::<winpaste_infra::database::DbState>()
        .and_then(|s| s.settings_repo.get("app.compact_mode").ok().flatten())
        .map(|v| v == "true")
        .unwrap_or(false)
}

/// 有些设置不只是存库：热键要重注册、自启要写注册表、主题要立刻换。
/// Push the settings snapshot to the UI under message type `t`.
///
/// `settings` is the full snapshot the settings view stores (keys the engine
/// owns the runtime state for); `settings_changed` is the lighter form sent
/// after every `set`, which the UI merges into its cache and re-applies to the
/// screenshot/recorder/tray consumers without rebuilding the settings page
/// under a slider drag.
fn push_settings(app: &AppHandle, t: &str) {
    use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;
    let state = app.state::<winpaste_infra::database::DbState>();
    // 敏感值（API key、WebDAV 密码）不离开引擎进程：UI 只显示"已配置"，
    // 用户输入新值时才写入，由 settings_repo 负责加密。
    let mut settings = state
        .settings_repo
        .get_all()
        .unwrap_or_default()
        .into_iter()
        .filter(|(k, _)| !winpaste_infra::database::is_sensitive_key(k))
        .collect::<std::collections::HashMap<_, _>>();
    // 数据目录是只读展示项，不在 settings 表里，补进去。
    if let Some(dir) = app.try_state::<winpaste_core::app_state::AppDataDir>() {
        if let Ok(p) = dir.0.lock() {
            settings.insert("app.data_path".to_string(), p.display().to_string());
        }
    }
    // 设置页页脚的版本号：不在 settings 表里，按编译时版本补进去。
    settings.insert(
        "app.version".to_string(),
        env!("CARGO_PKG_VERSION").to_string(),
    );
    link::send(Msg {
        t: t.to_string(),
        settings,
        ..Default::default()
    });
}

/// Settings rows the engine owns a global hotkey for (the click-through one
/// lives in the Go host and is validated there).
fn is_engine_hotkey_key(key: &str) -> bool {
    matches!(
        key,
        "app.hotkey"
            | "app.screenshot_hotkey"
            | "app.record_hotkey"
            | "app.ocr_hotkey"
            | "app.rich_paste_hotkey"
            | "app.search_hotkey"
            | "app.sequential_hotkey"
    )
}

/// 快捷键比较忽略大小写与 Win/Super、Shift+符号等写法差异。
fn hotkey_values_match(a: &str, b: &str) -> bool {
    crate::app::setup::normalize_shortcut_string(a)
        .eq_ignore_ascii_case(&crate::app::setup::normalize_shortcut_string(b))
}

/// Ask the Go host to restart the whole app (host + engine).
///
/// The engine must not relaunch itself: the installed entry point is the Go
/// host (`WinPaste.exe`), which loads the engine DLL. The host owns the real
/// relaunch (and UAC elevation for `admin`).
fn restart_host(mode: &str) {
    if !link::is_connected() {
        winpaste_core::error!(">>> [IPC] restart requested but no UI is connected");
        return;
    }
    winpaste_core::info!(">>> [IPC] asking the host to restart ({})", mode);
    link::send(Msg {
        t: "restart_host".to_string(),
        mode: mode.to_string(),
        ..Default::default()
    });
}

fn apply_setting_side_effects(app: &AppHandle, key: &str, value: &str) {
    use crate::app::commands::{hotkey_cmd, system_cmd};
    use winpaste_infra::infrastructure::repository::settings_repo::SettingsRepository;
    match key {
        // 任何一个热键改了都要整体重注册：register_hotkey 会先 unregister_all，
        // 只补注册被改的那一个会把其它热键顺手注销掉。
        "app.hotkey" => {
            let db = app.state::<winpaste_infra::database::DbState>();
            let win_v = crate::app::hooks::is_win_v_hotkey(value);
            if win_v {
                let prev = app
                    .state::<winpaste_core::app_state::SettingsState>()
                    .main_hotkey
                    .lock()
                    .map(|v| v.clone())
                    .unwrap_or_default();
                if !prev.is_empty() && !crate::app::hooks::is_win_v_hotkey(&prev) {
                    let _ = db.settings_repo.set("app.pre_win_v_hotkey", &prev);
                }
            }
            if let Err(e) = hotkey_cmd::register_hotkey(app.clone(), value.to_string()) {
                winpaste_core::error!(">>> [IPC] hotkey {} failed: {}", value, e);
            }
        }
        "app.screenshot_hotkey"
        | "app.record_hotkey"
        | "app.ocr_hotkey"
        | "app.rich_paste_hotkey"
        | "app.search_hotkey"
        | "app.sequential_hotkey"
        | "app.sequential_mode" => {
            let main = app
                .state::<winpaste_core::app_state::SettingsState>()
                .main_hotkey
                .lock()
                .map(|v| v.clone())
                .unwrap_or_default();
            if let Err(e) = hotkey_cmd::register_hotkey(app.clone(), main) {
                winpaste_core::error!(
                    ">>> [IPC] re-register after {} = {} failed: {}",
                    key,
                    value,
                    e
                );
            }
        }
        "app.autostart" => {
            let _ = system_cmd::toggle_autostart(value == "true");
        }
        "app.use_win_v_shortcut" => {
            let want = value == "true";
            let db = app.state::<winpaste_infra::database::DbState>();
            let current = app
                .state::<winpaste_core::app_state::SettingsState>()
                .main_hotkey
                .lock()
                .map(|v| v.clone())
                .unwrap_or_default();
            // 与原版开关一致：开启时把主快捷键切到 Win+V（记住旧快捷键），
            // 关闭时切回旧快捷键。随后统一走 register_hotkey，避免只改一半状态
            // 把 DisabledHotkeys 弄丢、或者历史开了但 shell 仍占着 Win+V。
            let target = if want {
                if !crate::app::hooks::is_win_v_hotkey(&current) {
                    let _ = db.settings_repo.set("app.pre_win_v_hotkey", &current);
                }
                "Win+V".to_string()
            } else {
                db.settings_repo
                    .get("app.pre_win_v_hotkey")
                    .ok()
                    .flatten()
                    .filter(|v| !v.is_empty() && !crate::app::hooks::is_win_v_hotkey(v))
                    .unwrap_or_else(|| "Alt+C".to_string())
            };
            let _ = db.settings_repo.set("app.hotkey", &target);
            if let Err(e) = hotkey_cmd::register_hotkey(app.clone(), target) {
                winpaste_core::error!(">>> [IPC] use_win_v_shortcut toggle failed: {}", e);
            }
        }
        "app.hide_tray_icon" => {
            // 托盘由 Go 宿主负责；设置值已写库，宿主下次启动时读取。
        }
        "app.color_mode" => {
            let dark = match value {
                "dark" => true,
                "light" => false,
                _ => is_dark(app),
            };
            link::send(Msg {
                t: "theme".to_string(),
                dark,
                ..Default::default()
            });
        }
        _ => {}
    }
}

/// (count, limit, deletable) of the clipboard storage, when it is measurable.
fn storage_usage(app: &AppHandle) -> Option<(i32, i32, i32)> {
    let state = app.try_state::<winpaste_infra::database::DbState>()?;
    let conn = state.conn.lock().ok()?;
    let usage = state.repo.storage_usage_with_conn(&conn).ok()??;
    Some((usage.count, usage.limit, usage.deletable))
}

#[cfg(windows)]
struct PanelSearch {
    pid: u32,
    titled: Option<windows::Win32::Foundation::HWND>,
    visible: Option<windows::Win32::Foundation::HWND>,
}

#[cfg(windows)]
unsafe extern "system" fn find_panel_window(
    hwnd: windows::Win32::Foundation::HWND,
    lparam: windows::Win32::Foundation::LPARAM,
) -> windows::core::BOOL {
    use windows::core::BOOL;
    use windows::Win32::UI::WindowsAndMessaging::{
        GetWindowTextW, GetWindowThreadProcessId, IsWindowVisible,
    };

    let search = &mut *(lparam.0 as *mut PanelSearch);
    let mut pid = 0u32;
    GetWindowThreadProcessId(hwnd, Some(&mut pid));
    if pid != search.pid || !IsWindowVisible(hwnd).as_bool() {
        return BOOL(1);
    }
    if search.visible.is_none() {
        search.visible = Some(hwnd);
    }
    if search.titled.is_none() {
        let mut buf = [0u16; 64];
        let len = GetWindowTextW(hwnd, &mut buf);
        if len > 0 {
            let title = String::from_utf16_lossy(&buf[..len as usize]);
            // Sticky notes are "WinPaste 便签"; only the panel takes focus.
            if title == "WinPaste" {
                search.titled = Some(hwnd);
            }
        }
    }
    BOOL(1)
}

/// Put the panel window in front, from the process that has the input credit.
/// Finding it by its UI process rather than by class and title also survives
/// the panel not having created its window yet.
fn focus_panel_window(pid: u32) -> bool {
    #[cfg(windows)]
    unsafe {
        use windows::Win32::Foundation::LPARAM;
        use windows::Win32::UI::WindowsAndMessaging::{EnumWindows, SetForegroundWindow};

        if pid == 0 {
            return false;
        }
        let mut search = PanelSearch {
            pid,
            titled: None,
            visible: None,
        };
        if EnumWindows(
            Some(find_panel_window),
            LPARAM(&mut search as *mut PanelSearch as isize),
        )
        .is_err()
        {
            return false;
        }
        match search.titled.or(search.visible) {
            Some(hwnd) => {
                let _ = SetForegroundWindow(hwnd);
                true
            }
            None => false,
        }
    }
    #[cfg(not(windows))]
    {
        let _ = pid;
        false
    }
}

#[cfg(feature = "clipboard")]
fn toggle_pin(app: &AppHandle, id: i64) {
    let state = app.state::<winpaste_infra::database::DbState>();
    let conn = match state.conn.lock() {
        Ok(conn) => conn,
        Err(_) => return,
    };
    let pinned = state
        .repo
        .get_entry_by_id_with_conn(&conn, id)
        .ok()
        .flatten()
        .map(|entry| entry.is_pinned)
        .unwrap_or(false);
    match state.repo.toggle_pin_with_conn(&conn, id, !pinned) {
        Ok(_) => winpaste_core::info!(">>> [IPC] pin {} -> {}", id, !pinned),
        Err(e) => winpaste_core::error!(">>> [IPC] pin {} failed: {}", id, e),
    }
    drop(conn);
    refresh(app);
}

#[cfg(feature = "clipboard")]
fn delete_items(app: &AppHandle, ids: &[i64], single: i64) {
    let mut all: Vec<i64> = ids.to_vec();
    if all.is_empty() && single != 0 {
        all.push(single);
    }
    if all.is_empty() {
        return;
    }
    let state = app.state::<winpaste_infra::database::DbState>();
    let session = app.state::<winpaste_core::app_state::SessionHistory>();
    let app_data = app.state::<winpaste_core::app_state::AppDataDir>();
    {
        let mut session_items = session.inner().0.lock().unwrap();
        session_items.retain(|item| !all.contains(&item.id));
    }
    let data_dir = match app_data.0.lock() {
        Ok(dir) => dir.clone(),
        Err(_) => return,
    };
    let mut removed = 0;
    for id in &all {
        crate::app::commands::history_cmd::invalidate_hover_preview(*id);
        if state.repo.delete(*id, Some(&data_dir)).is_ok() {
            removed += 1;
            let _ = app.emit("clipboard-removed", *id);
        }
    }
    winpaste_core::info!(">>> [IPC] deleted {} entries", removed);
    refresh(app);
}

/// Record the window the user is in, so the paste goes there after the panel
/// takes the foreground.
fn remember_foreground() {
    #[cfg(windows)]
    unsafe {
        use windows::Win32::UI::WindowsAndMessaging::GetForegroundWindow;
        let hwnd = GetForegroundWindow();
        let raw = hwnd.0 as isize;
        if raw != 0 {
            crate::LAST_ACTIVE_HWND.store(raw as usize, Ordering::Relaxed);
            winpaste_infra::infrastructure::windows_api::window_tracker::push_recent_foreground(
                raw as usize,
            );
        }
    }
}

/// Place the panel just below-right of the pointer, flipped and clamped so it
/// always lands on the monitor the pointer is on.
fn panel_position() -> (i32, i32) {
    #[cfg(windows)]
    unsafe {
        use windows::Win32::Foundation::POINT;
        use windows::Win32::Graphics::Gdi::{
            GetMonitorInfoW, MonitorFromPoint, MONITORINFO, MONITOR_DEFAULTTONEAREST,
        };
        use windows::Win32::UI::WindowsAndMessaging::GetCursorPos;

        let mut p = POINT::default();
        let _ = GetCursorPos(&mut p);
        let monitor = MonitorFromPoint(p, MONITOR_DEFAULTTONEAREST);
        let mut info = MONITORINFO {
            cbSize: std::mem::size_of::<MONITORINFO>() as u32,
            ..Default::default()
        };
        if !GetMonitorInfoW(monitor, &mut info).as_bool() {
            return (p.x, p.y);
        }
        let work = info.rcWork;
        let mut x = p.x + 12;
        let mut y = p.y + 12;
        if x + PANEL_W > work.right {
            x = p.x - PANEL_W - 12;
        }
        if y + PANEL_H > work.bottom {
            y = p.y - PANEL_H - 12;
        }
        x = x.clamp(work.left, (work.right - PANEL_W).max(work.left));
        y = y.clamp(work.top, (work.bottom - PANEL_H).max(work.top));
        (x, y)
    }
    #[cfg(not(windows))]
    {
        (0, 0)
    }
}

fn is_dark(app: &AppHandle) -> bool {
    let color_mode = app
        .try_state::<winpaste_core::app_state::SettingsState>()
        .and_then(|s| s.color_mode.lock().ok().map(|t| t.clone()))
        .unwrap_or_else(|| "dark".to_string());
    match color_mode.as_str() {
        "dark" => true,
        "system" => {
            use winreg::enums::HKEY_CURRENT_USER;
            use winreg::RegKey;
            let hkcu = RegKey::predef(HKEY_CURRENT_USER);
            hkcu.open_subkey(r"Software\Microsoft\Windows\CurrentVersion\Themes\Personalize")
                .ok()
                .and_then(|k| k.get_value::<u32, _>("AppsUseLightTheme").ok())
                .map(|light| light == 0)
                .unwrap_or(false)
        }
        _ => false,
    }
}

fn spawn_ui(app: &AppHandle, port: u16) {
    let exe = ui_exe(app);
    if !exe.exists() {
        winpaste_core::error!(">>> [IPC] UI binary not found: {:?}", exe);
        return;
    }
    // The UI is a GUI process: give its stdout/stderr a file, otherwise a
    // startup failure is invisible.
    let log_path = std::env::temp_dir().join("winpaste-ui.log");
    let log = std::fs::OpenOptions::new()
        .create(true)
        .append(true)
        .open(&log_path)
        .ok();

    let mut cmd = std::process::Command::new(&exe);
    cmd.arg("--addr").arg(format!("127.0.0.1:{}", port));
    if let Some(file) = log {
        if let Ok(dup) = file.try_clone() {
            cmd.stdout(std::process::Stdio::from(file));
            cmd.stderr(std::process::Stdio::from(dup));
        }
    }

    match cmd.spawn() {
        Ok(child) => {
            UI_PID.store(child.id(), Ordering::SeqCst);
            winpaste_core::info!(">>> [IPC] UI started: {:?} (pid {})", exe, child.id())
        }
        Err(e) => winpaste_core::error!(">>> [IPC] cannot start UI {:?}: {}", exe, e),
    }
}

/// Debug builds publish the loopback port so `mygo dev` can attach to the real
/// engine (`WINPASTE_UI_NO_SPAWN=1` keeps the engine from starting its own
/// panel next to the hot reloading one).
fn dev_addr_file() -> PathBuf {
    std::env::temp_dir().join("winpaste-ui.addr")
}

fn publish_dev_addr(path: &std::path::Path, port: u16) {
    let tmp = path.with_extension(format!("tmp{}", std::process::id()));
    if let Err(e) = std::fs::write(&tmp, format!("127.0.0.1:{}\n", port)) {
        winpaste_core::error!(">>> [IPC] cannot write {:?}: {}", tmp, e);
        return;
    }
    // Rename replaces the old address atomically; retry around a reader or a
    // previous engine that still has the old file open.
    for _ in 0..10 {
        match std::fs::rename(&tmp, path) {
            Ok(()) => return,
            Err(e) => {
                let _ = std::fs::remove_file(path);
                std::thread::sleep(std::time::Duration::from_millis(20));
                if std::fs::rename(&tmp, path).is_ok() {
                    return;
                }
                if std::fs::write(path, format!("127.0.0.1:{}\n", port)).is_ok() {
                    let _ = std::fs::remove_file(&tmp);
                    return;
                }
                winpaste_core::error!(">>> [IPC] cannot publish {:?}: {}", path, e);
                std::thread::sleep(std::time::Duration::from_millis(20));
            }
        }
    }
    let _ = std::fs::remove_file(&tmp);
}

fn external_ui() -> bool {
    winpaste_core::runtime::in_process_host() || std::env::var("WINPASTE_UI_NO_SPAWN").is_ok()
}

fn ui_exe(_app: &AppHandle) -> PathBuf {
    if let Ok(p) = std::env::var("WINPASTE_UI_EXE") {
        return PathBuf::from(p);
    }
    // Next to the app binary (bundled), else the dev build output.
    if let Ok(exe) = std::env::current_exe() {
        if let Some(dir) = exe.parent() {
            let beside = dir.join("winpaste-ui.exe");
            if beside.exists() {
                return beside;
            }
        }
    }
    PathBuf::from(r"..\ui\bin\winpaste-ui.exe")
}

#[cfg(test)]
mod shell_thumb_tests {
    use winpaste_infra::infrastructure::windows_api::shell_thumb::thumbnail_data_url;

    #[test]
    fn produces_a_png_for_a_real_file() {
        let png = r"C:\Windows\Web\Wallpaper\Windows\img0.jpg";
        if !std::path::Path::new(png).exists() {
            return;
        }
        let url = thumbnail_data_url(png, 96).expect("thumbnail");
        assert!(url.starts_with("data:image/png;base64,"));
    }

    #[test]
    fn missing_file_is_none() {
        assert!(thumbnail_data_url(r"Z:\no\such\file.mp4", 96).is_none());
    }
}

#[cfg(test)]
mod hotkey_value_tests {
    use super::hotkey_values_match;

    #[test]
    fn compares_hotkeys_semantically() {
        assert!(hotkey_values_match("Alt+C", "Alt+c"));
        assert!(hotkey_values_match("Win+V", "Super+v"));
        assert!(hotkey_values_match("Shift+!", "Shift+1"));
        assert!(!hotkey_values_match("Alt+C", "Alt+V"));
    }
}
