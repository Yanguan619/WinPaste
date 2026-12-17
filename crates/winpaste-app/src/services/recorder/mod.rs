//! Screen recording: DXGI/GDI capture + Media Foundation H.264 in the engine.
//!
//! The mygo UI owns the selection overlay and the floating control bar; it
//! sends the physical rectangle once and then pause / stop / cancel. Frames
//! stay inside this process, so nothing but tiny JSON messages crosses the IPC
//! link. GIF/WebP are opt-in exports, transcoded with the Windows decoder and
//! the pure-Rust `image` encoder, so ffmpeg is not needed at all.

#[cfg(windows)]
mod annot;
#[cfg(windows)]
mod audio;
#[cfg(windows)]
mod camera;
#[cfg(windows)]
mod capture;
#[cfg(windows)]
mod capture_dxgi;
#[cfg(windows)]
mod encode;
#[cfg(windows)]
mod frames;
#[cfg(windows)]
mod gif;
#[cfg(windows)]
mod retime;
#[cfg(windows)]
mod webp;
#[cfg(windows)]
mod window_capture;

#[cfg(windows)]
mod imp {
    use std::path::{Path, PathBuf};
    use std::sync::atomic::{AtomicBool, AtomicU64, Ordering};
    use std::sync::{Arc, Mutex, OnceLock};
    use std::thread;
    use std::time::{Duration, Instant};

    use crate::services::ipc::proto::{t as mt, Msg};

    use super::annot::AnnotLayer;
    use super::audio::AudioCapture;
    use super::camera::Camera;
    use super::capture::{self, Capture, Rect};
    use super::encode::{self, Encoder, TICKS_PER_SECOND};
    use super::gif;
    use super::{retime, webp};

    /// Frame rate on 60 Hz panels. The GIF sampler picks frames by timestamp,
    /// so it does not care about the recording rate.
    const DEFAULT_FPS: u32 = 60;
    /// Frame rate on monitors that can actually paint this fast: one frame
    /// costs ~8 ms to capture and encode at 1080p, and 90 fps gives an 11.1 ms
    /// budget against 16.7 ms at 60 — 120 fps would leave no headroom at all.
    const HIGH_FPS: u32 = 90;
    /// `WINPASTE_REC_FPS` may lower the rate (`30` on weak machines) or raise
    /// it (`120` when the screen keeps up).
    const MIN_FPS: u32 = 10;
    const MAX_FPS: u32 = 120;
    /// Hard stop so a forgotten recording cannot fill the disk.
    const MAX_SECONDS: f64 = 30.0 * 60.0;
    const MAX_DIM: i32 = 16384;

    struct Shared {
        stop: AtomicBool,
        cancel: AtomicBool,
        state: Mutex<ClockState>,
        export: Mutex<ExportOpts>,
        annot: Mutex<AnnotLayer>,
    }

    #[derive(Clone, Debug)]
    struct ExportOpts {
        format: String,
        speed: f64,
    }

    impl Default for ExportOpts {
        fn default() -> Self {
            Self {
                format: String::new(),
                speed: 1.0,
            }
        }
    }

    struct ClockState {
        paused: bool,
        paused_at: Option<Instant>,
        paused_for: Duration,
    }

    impl Shared {
        fn new() -> Self {
            Self {
                stop: AtomicBool::new(false),
                cancel: AtomicBool::new(false),
                state: Mutex::new(ClockState {
                    paused: false,
                    paused_at: None,
                    paused_for: Duration::ZERO,
                }),
                export: Mutex::new(ExportOpts::default()),
                annot: Mutex::new(AnnotLayer::default()),
            }
        }

        fn set_annotation(&self, path: std::path::PathBuf, version: u64) {
            self.annot
                .lock()
                .unwrap_or_else(|poisoned| poisoned.into_inner())
                .set(path, version);
        }

        fn active_elapsed(&self, start: Instant) -> Duration {
            let state = self
                .state
                .lock()
                .unwrap_or_else(|poisoned| poisoned.into_inner());
            let mut elapsed = start.elapsed().saturating_sub(state.paused_for);
            if state.paused {
                if let Some(at) = state.paused_at {
                    elapsed = elapsed.saturating_sub(at.elapsed());
                }
            }
            elapsed
        }

        fn toggle_pause(&self) {
            let mut state = self
                .state
                .lock()
                .unwrap_or_else(|poisoned| poisoned.into_inner());
            if state.paused {
                if let Some(at) = state.paused_at.take() {
                    state.paused_for += at.elapsed();
                }
                state.paused = false;
            } else {
                state.paused = true;
                state.paused_at = Some(Instant::now());
            }
        }

        fn paused(&self) -> bool {
            self.state
                .lock()
                .unwrap_or_else(|poisoned| poisoned.into_inner())
                .paused
        }
    }

    struct Active {
        id: u64,
        shared: Arc<Shared>,
        _handle: thread::JoinHandle<()>,
    }

    static ACTIVE: OnceLock<Mutex<Option<Active>>> = OnceLock::new();
    static NEXT_ID: AtomicU64 = AtomicU64::new(1);

    fn active() -> &'static Mutex<Option<Active>> {
        ACTIVE.get_or_init(|| Mutex::new(None))
    }

    fn clear_if_current(id: u64) {
        let mut slot = active()
            .lock()
            .unwrap_or_else(|poisoned| poisoned.into_inner());
        if slot.as_ref().map(|a| a.id) == Some(id) {
            *slot = None;
        }
    }

    fn notify(t: &str, text: &str) {
        crate::services::ipc::link::send(Msg {
            t: t.to_string(),
            text: text.to_string(),
            ..Default::default()
        });
    }

    fn fail(text: &str) {
        winpaste_core::error!(">>> [REC] {}", text);
        notify(mt::RECORD_FAILED, text);
    }

    /// Everything the UI knows about one recording.
    #[derive(Clone, Debug, Default)]
    pub struct StartOpts {
        pub x: i32,
        pub y: i32,
        pub w: i32,
        pub h: i32,
        /// Non-zero selects window capture.
        pub hwnd: u64,
        pub window: bool,
        pub app: String,
        pub title: String,
        /// off | system | mic | both. Empty means off.
        pub audio: String,
    }

    /// How the finished clip is written out.
    #[derive(Clone, Debug, Default)]
    pub struct StopOpts {
        pub save: bool,
        /// mp4 | gif | webp; empty means MP4.
        pub format: String,
        /// 0.2..=2.0; 0 keeps real time.
        pub speed: f64,
    }

    /// The selection rectangle comes from the mygo overlay in physical pixels.
    pub fn start(x: i32, y: i32, w: i32, h: i32) {
        start_with(StartOpts {
            x,
            y,
            w,
            h,
            ..Default::default()
        });
    }

    pub fn start_with(opts: StartOpts) {
        let (x, y, w, h) = (opts.x, opts.y, opts.w, opts.h);
        let mut slot = active()
            .lock()
            .unwrap_or_else(|poisoned| poisoned.into_inner());
        if slot.is_some() {
            winpaste_core::info!(">>> [REC] start ignored: already recording");
            return;
        }
        if w < 16 || h < 16 || w > MAX_DIM || h > MAX_DIM {
            drop(slot);
            fail("录制区域太小");
            return;
        }
        // H.264 wants even dimensions.
        let w = w - w % 2;
        let h = h - h % 2;
        let (_, (out_w, out_h)) = plan(Rect { x, y, w, h }, false);
        let Some(temp) = temp_path() else {
            drop(slot);
            fail("找不到临时目录");
            return;
        };

        let id = NEXT_ID.fetch_add(1, Ordering::Relaxed);
        let shared = Arc::new(Shared::new());
        let worker = shared.clone();
        let temp_for_thread = temp.clone();
        let thread_opts = opts.clone();
        let handle = match thread::Builder::new()
            .name("winpaste-rec".into())
            .spawn(move || {
                let result = run_session(&thread_opts, &temp_for_thread, &worker);
                if let Err(e) = result {
                    fail(&e);
                }
                clear_if_current(id);
            }) {
            Ok(handle) => handle,
            Err(e) => {
                drop(slot);
                fail(&format!("启动录制线程失败：{e}"));
                return;
            }
        };
        *slot = Some(Active {
            id,
            shared,
            _handle: handle,
        });
        winpaste_core::info!(
            ">>> [REC] start {}x{} at ({}, {}) -> {}x{} @{}fps{}",
            w,
            h,
            x,
            y,
            out_w,
            out_h,
            fps(Rect { x, y, w, h }),
            if opts.window {
                format!(" window hwnd={} ({})", opts.hwnd, opts.title)
            } else {
                String::new()
            }
        );
    }

    pub fn toggle_pause() {
        let slot = active()
            .lock()
            .unwrap_or_else(|poisoned| poisoned.into_inner());
        if let Some(a) = slot.as_ref() {
            a.shared.toggle_pause();
        }
    }

    /// Stop the current recording. `save == false` discards it. Returns
    /// immediately; the worker thread finalizes the file in the background.
    pub fn stop(save: bool) {
        stop_with(StopOpts {
            save,
            ..Default::default()
        });
    }

    pub fn stop_with(opts: StopOpts) {
        let taken = active()
            .lock()
            .unwrap_or_else(|poisoned| poisoned.into_inner())
            .take();
        let Some(a) = taken else { return };
        a.shared.cancel.store(!opts.save, Ordering::SeqCst);
        {
            let mut export = a
                .shared
                .export
                .lock()
                .unwrap_or_else(|poisoned| poisoned.into_inner());
            *export = ExportOpts {
                format: opts.format.trim().to_ascii_lowercase(),
                speed: normalize_speed(opts.speed),
            };
        }
        a.shared.stop.store(true, Ordering::SeqCst);
        winpaste_core::info!(
            ">>> [REC] stop (save={}, format={}, speed={:.2})",
            opts.save,
            if opts.format.is_empty() {
                "mp4 (default)"
            } else {
                opts.format.as_str()
            },
            normalize_speed(opts.speed)
        );
    }

    pub fn set_annotation(path: std::path::PathBuf, version: u64) {
        let slot = active()
            .lock()
            .unwrap_or_else(|poisoned| poisoned.into_inner());
        if let Some(a) = slot.as_ref() {
            a.shared.set_annotation(path, version);
        }
    }

    fn run_session(opts: &StartOpts, temp: &Path, shared: &Arc<Shared>) -> Result<(), String> {
        capture::use_physical_pixels();
        encode::init()?;
        let result = record_loop(opts, temp, shared);
        if result.is_err() {
            // A half-written MP4 is useless; cancellation removes its own file.
            let _ = std::fs::remove_file(temp);
        }
        encode::shutdown();
        result
    }

    fn record_loop(opts: &StartOpts, temp: &Path, shared: &Arc<Shared>) -> Result<(), String> {
        let rect = Rect {
            x: opts.x,
            y: opts.y,
            w: opts.w,
            h: opts.h,
        };
        let window_mode = opts.window && opts.hwnd != 0;
        let (mut camera, out) = plan(rect, window_mode);
        let exact = camera.is_some() || (out.0 == rect.w && out.1 == rect.h);
        let mut capture = if window_mode {
            Capture::new_window(rect, opts.hwnd)?
        } else {
            Capture::new(out.0, out.1, rect, exact)?
        };
        let fps = fps(rect).min(capture.max_fps());
        let mut audio = if matches!(opts.audio.as_str(), "system" | "mic" | "both") {
            match AudioCapture::start(&opts.audio) {
                Ok(a) => Some(a),
                Err(e) => {
                    winpaste_core::error!(">>> [REC] audio unavailable: {}", e);
                    crate::services::ipc::link::send(Msg {
                        t: "toast".to_string(),
                        text: "音频设备不可用，已静音录制".to_string(),
                        ..Default::default()
                    });
                    None
                }
            }
        } else {
            None
        };
        let mut enc = if audio.is_some() {
            match Encoder::new_with_audio(temp, out.0 as u32, out.1 as u32, fps) {
                Ok(e) => e,
                Err(err) => {
                    winpaste_core::error!(
                        ">>> [REC] AAC encoder unavailable, recording silent: {}",
                        err
                    );
                    audio = None;
                    Encoder::new(temp, out.0 as u32, out.1 as u32, fps)?
                }
            }
        } else {
            Encoder::new(temp, out.0 as u32, out.1 as u32, fps)?
        };
        winpaste_core::info!(
            ">>> [REC] capture={} {}x{} @{}fps",
            capture.name(),
            out.0,
            out.1,
            fps
        );
        if let Some(cam) = camera.as_mut() {
            if let Some((cx, cy)) = capture::cursor_pos() {
                cam.update(cx - rect.x, cy - rect.y, Duration::ZERO);
            }
        }
        notify(mt::RECORD_STARTED, "");

        let start = Instant::now();
        let interval = Duration::from_secs_f64(1.0 / fps as f64);
        let interval_ticks = (TICKS_PER_SECOND as f64 / fps as f64).round() as i64;
        let mut next_at = Duration::ZERO;
        let mut last_frame_at = Duration::ZERO;
        let mut frames = 0u64;
        let mut frozen = Duration::ZERO;
        let mut frozen_at: Option<Instant> = None;
        let mut window_closed = false;

        while !shared.stop.load(Ordering::Relaxed) {
            let active = shared.active_elapsed(start);
            if active > Duration::from_secs_f64(MAX_SECONDS) {
                winpaste_core::info!(">>> [REC] reached the 30 minute cap");
                break;
            }
            // Paused: keep the clock still and write nothing. Encoding frames
            // at a frozen timestamp would only bloat the file and waste CPU.
            if shared.paused() {
                if let Some(a) = audio.as_mut() {
                    a.poll(true);
                }
                thread::sleep(Duration::from_millis(50));
                continue;
            }
            if window_mode {
                if capture.window_closed() {
                    window_closed = true;
                    break;
                }
                if capture.window_paused() {
                    if frozen_at.is_none() {
                        frozen_at = Some(Instant::now());
                    }
                    if let Some(a) = audio.as_mut() {
                        a.poll(true);
                    }
                    thread::sleep(Duration::from_millis(50));
                    continue;
                }
                if let Some(at) = frozen_at.take() {
                    frozen += at.elapsed();
                }
            }
            let video = active.saturating_sub(frozen);
            if video + Duration::from_millis(2) < next_at {
                let wait = next_at.saturating_sub(video).min(Duration::from_millis(4));
                thread::sleep(wait);
                continue;
            }

            let cursor = capture::cursor_pos();
            let src = if window_mode {
                match capture.window_rect() {
                    Some(r) => r,
                    None => {
                        window_closed = true;
                        break;
                    }
                }
            } else if let Some(cam) = camera.as_mut() {
                let (cx, cy) = cursor.unwrap_or((rect.x, rect.y));
                cam.update(
                    cx - rect.x,
                    cy - rect.y,
                    active.saturating_sub(last_frame_at),
                );
                let (ox, oy, cw, ch) = cam.rect();
                Rect {
                    x: rect.x + ox,
                    y: rect.y + oy,
                    w: cw,
                    h: ch,
                }
            } else {
                rect
            };
            capture.grab(src, cursor)?;
            if capture.name() == "wgc" {
                let mut layer = shared
                    .annot
                    .lock()
                    .unwrap_or_else(|poisoned| poisoned.into_inner());
                layer.composite(capture.pixels_mut(), out.0 as u32, out.1 as u32);
            }
            let pix = capture.pixels();
            let pts = (video.as_nanos() / 100) as i64;
            enc.write(pix, pts, interval_ticks)?;
            if let Some(a) = audio.as_mut() {
                a.poll(false);
                let mut failed = false;
                while let Some((pcm, apts, adur)) = a.take(4800) {
                    if let Err(e) = enc.write_audio(&pcm, apts, adur) {
                        winpaste_core::error!(">>> [REC] audio write failed, muting: {}", e);
                        failed = true;
                        break;
                    }
                }
                if failed {
                    audio = None;
                }
            }
            frames += 1;
            last_frame_at = active;
            next_at += interval;
            if video > next_at + interval * 2 {
                next_at = video + interval;
            }
        }

        if shared.cancel.load(Ordering::SeqCst) {
            drop(enc);
            let _ = std::fs::remove_file(temp);
            notify(mt::RECORD_CANCELLED, "");
            return Ok(());
        }
        let duration = shared.active_elapsed(start).saturating_sub(frozen);
        winpaste_core::info!(
            ">>> [REC] captured {} frames in {:.2}s",
            frames,
            duration.as_secs_f64()
        );
        if frames < 2 {
            drop(enc);
            let _ = std::fs::remove_file(temp);
            return Err("录屏失败：没有抓到画面".into());
        }
        if let Some(a) = audio.as_mut() {
            a.poll(shared.paused());
            if let Some((pcm, apts, adur)) = a.flush() {
                if let Err(e) = enc.write_audio(&pcm, apts, adur) {
                    winpaste_core::error!(">>> [REC] audio flush failed: {}", e);
                }
            }
        }
        drop(audio);
        enc.finish()?;
        let export = shared
            .export
            .lock()
            .unwrap_or_else(|poisoned| poisoned.into_inner())
            .clone();
        finish_file(temp, duration, &export)?;
        if window_closed {
            crate::services::ipc::link::send(Msg {
                t: "toast".to_string(),
                text: "录制窗口已关闭，已保存已录内容".to_string(),
                ..Default::default()
            });
        }
        Ok(())
    }

    fn finish_file(temp: &Path, duration: Duration, export: &ExportOpts) -> Result<(), String> {
        let started = Instant::now();
        let speed = normalize_speed(export.speed);
        // Stopping without an explicit format must take the fast path: the
        // MP4 is already encoded, so this is a move. GIF/WebP require a full
        // decode + transcode and are only used when the export panel asked
        // for them.
        let format = export_format(&export.format);
        let mut out = temp.to_path_buf();
        match format {
            "gif" => {
                let gif_path = temp.with_extension("gif");
                match gif::convert_speed(temp, &gif_path, speed) {
                    Ok(frames) => {
                        winpaste_core::info!(">>> [REC] gif: {} frames @{:.2}x", frames, speed);
                        let _ = std::fs::remove_file(temp);
                        out = gif_path;
                    }
                    Err(e) => {
                        winpaste_core::error!(">>> [REC] gif conversion failed, keeping mp4: {}", e)
                    }
                }
            }
            "webp" => {
                let webp_path = temp.with_extension("webp");
                match webp::convert_speed(temp, &webp_path, speed) {
                    Ok(frames) => {
                        winpaste_core::info!(">>> [REC] webp: {} frames @{:.2}x", frames, speed);
                        let _ = std::fs::remove_file(temp);
                        out = webp_path;
                    }
                    Err(e) => winpaste_core::error!(
                        ">>> [REC] webp conversion failed, keeping mp4: {}",
                        e
                    ),
                }
            }
            _ => {}
        }
        // MP4 at a non-default speed is re-encoded once with scaled sample
        // timestamps; remuxing without a muxer dependency is not possible.
        if (speed - 1.0).abs() > 0.001 && out == temp {
            let rel = temp.with_extension("speed.mp4");
            match retime::export(temp, &rel, speed) {
                Ok(frames) => {
                    winpaste_core::info!(">>> [REC] mp4 retime: {} frames @{:.2}x", frames, speed);
                    let _ = std::fs::remove_file(temp);
                    out = rel;
                }
                Err(e) => {
                    winpaste_core::error!(">>> [REC] mp4 retime failed, keeping real time: {}", e)
                }
            }
        }
        let dir = save_dir().ok_or_else(|| "找不到保存目录".to_string())?;
        std::fs::create_dir_all(&dir).map_err(|e| format!("创建保存目录失败：{e}"))?;
        let name = format!(
            "录屏 {}.{}",
            chrono::Local::now().format("%Y-%m-%d %H-%M-%S"),
            out.extension().and_then(|e| e.to_str()).unwrap_or("mp4")
        );
        let final_path = dir.join(name);
        move_file(&out, &final_path).map_err(|e| format!("保存录屏失败：{e}"))?;
        winpaste_core::info!(
            ">>> [REC] finalized {:.2}s clip as {} in {:.2}s: {:?}",
            duration.as_secs_f64(),
            format,
            started.elapsed().as_secs_f64(),
            final_path
        );

        match unsafe {
            winpaste_infra::infrastructure::windows_api::win_clipboard::set_clipboard_files(vec![
                final_path.to_string_lossy().into_owned(),
            ])
        } {
            Ok(()) => {
                winpaste_core::info!(">>> [REC] copied to clipboard: {:?}", final_path);
                notify(mt::RECORD_SAVED, &final_path.to_string_lossy());
            }
            Err(e) => {
                winpaste_core::error!(">>> [REC] clipboard failed: {}", e);
                notify(mt::RECORD_SAVED, &final_path.to_string_lossy());
            }
        }
        Ok(())
    }

    fn move_file(src: &Path, dst: &Path) -> std::io::Result<()> {
        match std::fs::rename(src, dst) {
            Ok(()) => Ok(()),
            Err(_) => {
                // Different volume (portable data dir on another drive).
                std::fs::copy(src, dst)?;
                let _ = std::fs::remove_file(src);
                Ok(())
            }
        }
    }

    fn normalize_speed(speed: f64) -> f64 {
        if !speed.is_finite() || speed <= 0.0 {
            1.0
        } else {
            speed.clamp(0.2, 2.0)
        }
    }

    fn export_format(requested: &str) -> &'static str {
        match requested {
            "gif" => "gif",
            "webp" => "webp",
            _ => "mp4",
        }
    }

    fn temp_path() -> Option<PathBuf> {
        let base = std::env::var_os("LOCALAPPDATA")
            .map(PathBuf::from)
            .unwrap_or_else(std::env::temp_dir);
        let dir = base.join("WinPaste").join("recordings");
        std::fs::create_dir_all(&dir).ok()?;
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        Some(dir.join(format!("winpaste-rec-{nanos}.mp4")))
    }

    fn save_dir() -> Option<PathBuf> {
        let home = std::env::var_os("USERPROFILE").map(PathBuf::from)?;
        Some(home.join("Pictures").join("WinPaste"))
    }

    fn auto_zoom() -> bool {
        match std::env::var("WINPASTE_REC_AUTOZOOM")
            .unwrap_or_default()
            .to_ascii_lowercase()
            .as_str()
        {
            "0" | "false" | "off" | "no" => false,
            _ => true,
        }
    }

    /// Refresh rate of the monitor showing `rect`, in Hz, or 60 when it cannot
    /// be queried. A 60 Hz panel only composes 60 distinct desktop images per
    /// second, so recording faster there would just duplicate frames.
    fn refresh_hz(rect: Rect) -> u32 {
        use windows::core::PCWSTR;
        use windows::Win32::Foundation::RECT;
        use windows::Win32::Graphics::Gdi::{
            EnumDisplaySettingsW, GetMonitorInfoW, MonitorFromRect, DEVMODEW,
            ENUM_CURRENT_SETTINGS, MONITORINFOEXW, MONITOR_DEFAULTTONEAREST,
        };

        let bounds = RECT {
            left: rect.x,
            top: rect.y,
            right: rect.right(),
            bottom: rect.bottom(),
        };
        unsafe {
            let monitor = MonitorFromRect(&bounds, MONITOR_DEFAULTTONEAREST);
            if monitor.0.is_null() {
                return 60;
            }
            let mut info: MONITORINFOEXW = std::mem::zeroed();
            info.monitorInfo.cbSize = std::mem::size_of::<MONITORINFOEXW>() as u32;
            if !GetMonitorInfoW(monitor, &mut info.monitorInfo as *mut _).as_bool() {
                return 60;
            }
            let mut mode: DEVMODEW = std::mem::zeroed();
            mode.dmSize = std::mem::size_of::<DEVMODEW>() as u16;
            if !EnumDisplaySettingsW(
                PCWSTR(info.szDevice.as_ptr()),
                ENUM_CURRENT_SETTINGS,
                &mut mode,
            )
            .as_bool()
            {
                return 60;
            }
            mode.dmDisplayFrequency.max(1)
        }
    }

    /// Frame rate for both capture and encoding, and for the encoder's
    /// timeline: 90 fps on high-refresh displays, 60 fps otherwise.
    /// `WINPASTE_REC_FPS` pins it (10..=120).
    fn fps(rect: Rect) -> u32 {
        let requested = std::env::var("WINPASTE_REC_FPS")
            .ok()
            .and_then(|v| v.trim().parse::<u32>().ok());
        choose_fps(requested, refresh_hz(rect))
    }

    fn choose_fps(requested: Option<u32>, refresh_hz: u32) -> u32 {
        match requested {
            Some(v) if (MIN_FPS..=MAX_FPS).contains(&v) => v,
            _ if refresh_hz >= HIGH_FPS => HIGH_FPS,
            _ => DEFAULT_FPS,
        }
    }

    /// Auto-zoom camera plus the encoded frame size for one selection. With
    /// the camera on, the crop size is the frame size, so capture stays 1:1.
    fn plan(rect: Rect, window_mode: bool) -> (Option<Camera>, (i32, i32)) {
        let camera = if auto_zoom() && !window_mode {
            Camera::new(rect.w, rect.h)
        } else {
            None
        };
        let out = match camera.as_ref() {
            Some(cam) => cam.crop_size(),
            None => output_size(rect.w, rect.h),
        };
        (camera, out)
    }

    /// Cap at 1920x1080 while keeping the selection's aspect ratio.
    fn output_size(w: i32, h: i32) -> (i32, i32) {
        let (mut ow, mut oh) = (w, h);
        if ow > 1920 || oh > 1080 {
            let scale = (1920.0 / ow as f64).min(1080.0 / oh as f64);
            ow = even((ow as f64 * scale).round() as i32);
            oh = even((oh as f64 * scale).round() as i32);
        }
        (ow.max(2), oh.max(2))
    }

    fn even(v: i32) -> i32 {
        if v < 2 {
            2
        } else {
            v - v % 2
        }
    }

    #[cfg(test)]
    mod tests {
        use super::*;

        #[test]
        fn caps_at_1080p() {
            assert_eq!(output_size(640, 480), (640, 480));
            assert_eq!(output_size(3840, 2160), (1920, 1080));
            assert_eq!(output_size(2560, 1080), (1920, 810));
        }

        #[test]
        fn empty_export_format_takes_the_fast_mp4_path() {
            // Stopping with the hotkey / tray action leaves the format empty.
            // It must not silently transcode an 8 s clip to GIF: the MP4 is
            // already encoded and finalizing it is just a file move.
            assert_eq!(export_format(""), "mp4");
            assert_eq!(export_format("MP4"), "mp4");
            assert_eq!(export_format("gif"), "gif");
            assert_eq!(export_format("webp"), "webp");
        }

        #[test]
        fn picks_the_frame_rate_from_the_panel() {
            // 60 Hz panels cannot show more than 60 distinct frames anyway.
            assert_eq!(choose_fps(None, 60), 60);
            assert_eq!(choose_fps(None, 59), 60);
            // High-refresh panels get 90, not 120: 120 leaves no encode headroom.
            assert_eq!(choose_fps(None, 90), 90);
            assert_eq!(choose_fps(None, 240), 90);
            // An explicit request wins, within the supported range.
            assert_eq!(choose_fps(Some(30), 240), 30);
            assert_eq!(choose_fps(Some(120), 60), 120);
            assert_eq!(choose_fps(Some(5), 60), 60);
            assert_eq!(choose_fps(Some(240), 240), 90);
        }

        #[test]
        fn plan_keeps_the_encoded_frame_1_to_1() {
            // Camera on: the crop is exactly the encoded frame, so the capture
            // back end never has to rescale.
            let (camera, out) = plan(
                Rect {
                    x: 0,
                    y: 0,
                    w: 2560,
                    h: 1600,
                },
                false,
            );
            let camera = camera.expect("camera");
            assert_eq!(out, camera.crop_size());
            assert!(out.0 <= 1920 && out.1 <= 1080, "{out:?}");
        }

        /// Writes a real 60 fps clip from the live desktop so the pipeline can
        /// be inspected with ffprobe. Kept out of the default run because it
        /// touches the screen and the Media Foundation encoder.
        #[test]
        #[ignore = "records the live desktop"]
        fn records_a_short_dxgi_clip() {
            capture::use_physical_pixels();
            encode::init().expect("mf");
            let rect = Rect {
                x: 0,
                y: 0,
                w: 1280,
                h: 800,
            };
            let (mut camera, out) = plan(rect, false);
            let exact = camera.is_some() || (out.0 == rect.w && out.1 == rect.h);
            let mut capture = Capture::new(out.0, out.1, rect, exact).expect("capture");
            assert_eq!(capture.name(), "dxgi", "expected desktop duplication");
            let path = std::env::temp_dir().join("winpaste-rec-dxgi-test.mp4");
            let mut enc = Encoder::new(&path, out.0 as u32, out.1 as u32, 60).expect("encoder");
            let interval = TICKS_PER_SECOND / 60;
            let dt = Duration::from_secs_f64(1.0 / 60.0);
            let mut cursor = (rect.w / 2, rect.h / 2);
            for i in 0..120 {
                let src = if let Some(cam) = camera.as_mut() {
                    cursor.0 = (cursor.0 + 17) % rect.w;
                    cursor.1 = (cursor.1 + 11) % rect.h;
                    cam.update(cursor.0, cursor.1, dt);
                    let (ox, oy, cw, ch) = cam.rect();
                    Rect {
                        x: rect.x + ox,
                        y: rect.y + oy,
                        w: cw,
                        h: ch,
                    }
                } else {
                    rect
                };
                capture
                    .grab(src, Some((rect.x + cursor.0, rect.y + cursor.1)))
                    .expect("grab");
                enc.write(capture.pixels(), i as i64 * interval, interval)
                    .expect("write");
            }
            enc.finish().expect("finish");
            encode::shutdown();
            let size = std::fs::metadata(&path).map(|m| m.len()).unwrap_or(0);
            assert!(size > 10_000, "clip is only {size} bytes");
            println!(">>> wrote {}", path.display());
        }

        /// Same pipeline at the 1080p encode cap, where the camera crop is the
        /// largest frame the encoder will ever see.
        #[test]
        #[ignore = "records the live desktop"]
        fn records_a_full_screen_clip() {
            use windows::Win32::UI::WindowsAndMessaging::{
                GetSystemMetrics, SM_CXSCREEN, SM_CYSCREEN,
            };
            capture::use_physical_pixels();
            encode::init().expect("mf");
            let rect = Rect {
                x: 0,
                y: 0,
                w: unsafe { GetSystemMetrics(SM_CXSCREEN) },
                h: unsafe { GetSystemMetrics(SM_CYSCREEN) },
            };
            let (mut camera, out) = plan(rect, false);
            let exact = camera.is_some() || (out.0 == rect.w && out.1 == rect.h);
            let mut capture = Capture::new(out.0, out.1, rect, exact).expect("capture");
            let fps = fps(rect).min(capture.max_fps());
            println!(">>> capture={} fps={}", capture.name(), fps);
            let path = std::env::temp_dir().join("winpaste-rec-full-test.mp4");
            let mut enc = Encoder::new(&path, out.0 as u32, out.1 as u32, fps).expect("encoder");
            let interval = TICKS_PER_SECOND / fps as i64;
            let dt = Duration::from_secs_f64(1.0 / fps as f64);
            let started = Instant::now();
            let mut capture_time = Duration::ZERO;
            let mut encode_time = Duration::ZERO;
            for i in 0..120 {
                let src = if let Some(cam) = camera.as_mut() {
                    let x = (i * 97) % rect.w;
                    let y = (i * 61) % rect.h;
                    cam.update(x, y, dt);
                    let (ox, oy, cw, ch) = cam.rect();
                    Rect {
                        x: rect.x + ox,
                        y: rect.y + oy,
                        w: cw,
                        h: ch,
                    }
                } else {
                    rect
                };
                let t0 = Instant::now();
                capture.grab(src, Some((0, 0))).expect("grab");
                let t1 = Instant::now();
                enc.write(capture.pixels(), i as i64 * interval, interval)
                    .expect("write");
                let t2 = Instant::now();
                capture_time += t1 - t0;
                encode_time += t2 - t1;
            }
            enc.finish().expect("finish");
            encode::shutdown();
            let elapsed = started.elapsed();
            println!(
                ">>> full screen {}x{} -> {}x{} in {:?} ({:.1} ms/frame, capture {:.1}, encode {:.1})",
                rect.w,
                rect.h,
                out.0,
                out.1,
                elapsed,
                elapsed.as_secs_f64() * 1000.0 / 120.0,
                capture_time.as_secs_f64() * 1000.0 / 120.0,
                encode_time.as_secs_f64() * 1000.0 / 120.0
            );
            assert!(
                elapsed.as_secs_f64() < 120.0 / fps as f64,
                "pipeline is slower than real time: {elapsed:?}"
            );
        }
    }
}

#[cfg(windows)]
pub use imp::{
    set_annotation, start, start_with, stop, stop_with, toggle_pause, StartOpts, StopOpts,
};

#[cfg(not(windows))]
pub fn start(_x: i32, _y: i32, _w: i32, _h: i32) {}

#[cfg(not(windows))]
#[derive(Clone, Debug, Default)]
pub struct StartOpts {
    pub x: i32,
    pub y: i32,
    pub w: i32,
    pub h: i32,
    pub hwnd: u64,
    pub window: bool,
    pub app: String,
    pub title: String,
    pub audio: String,
}

#[cfg(not(windows))]
pub fn start_with(_opts: StartOpts) {}

#[cfg(not(windows))]
pub fn toggle_pause() {}

#[cfg(not(windows))]
pub fn stop(_save: bool) {}

#[cfg(not(windows))]
#[derive(Clone, Debug, Default)]
pub struct StopOpts {
    pub save: bool,
    pub format: String,
    pub speed: f64,
}

#[cfg(not(windows))]
pub fn stop_with(_opts: StopOpts) {}

#[cfg(not(windows))]
pub fn set_annotation(_path: std::path::PathBuf, _version: u64) {}
