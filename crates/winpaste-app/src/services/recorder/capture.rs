//! Screen capture for the recorder.
//!
//! Two back ends share one output buffer: DXGI Desktop Duplication (GPU copy,
//! 60 fps) and GDI `BitBlt` (works everywhere, used as the fallback). Both
//! land in the same top-down BGRA DIB, so the encoder, the cursor overlay and
//! the auto-zoom camera do not care which one produced a frame.
//!
//! Coordinates are physical pixels: the worker thread switches itself to
//! per-monitor DPI so GDI never hands back virtualized coordinates.

use std::ffi::c_void;
use std::mem::size_of;
use std::ptr;

use windows::Win32::Foundation::POINT;
use windows::Win32::Graphics::Gdi::{
    BitBlt, CreateCompatibleDC, CreateDIBSection, DeleteDC, DeleteObject, GetDC, ReleaseDC,
    SelectObject, SetStretchBltMode, StretchBlt, BITMAPINFO, BITMAPINFOHEADER, CAPTUREBLT,
    DIB_RGB_COLORS, HALFTONE, HBITMAP, HDC, HGDIOBJ, SRCCOPY,
};
use windows::Win32::UI::HiDpi::{
    SetThreadDpiAwarenessContext, DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2,
};
use windows::Win32::UI::WindowsAndMessaging::{
    DrawIconEx, GetCursorInfo, GetIconInfo, CURSORINFO, CURSOR_SHOWING, DI_NORMAL, HICON, ICONINFO,
};

use super::capture_dxgi::DxgiGrabber;
use super::window_capture::{self, WindowCapture, WindowState};

/// Switch the calling thread to physical screen pixels. GetDC(NULL) would
/// otherwise be virtualized in a DPI-unaware process, and a 150% display would
/// record a scaled-down 1280x720 desktop.
pub fn use_physical_pixels() {
    unsafe {
        SetThreadDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
    }
}

/// System cursor in physical screen pixels.
pub fn cursor_pos() -> Option<(i32, i32)> {
    let mut p = POINT::default();
    unsafe {
        if windows::Win32::UI::WindowsAndMessaging::GetCursorPos(&mut p).is_ok() {
            return Some((p.x, p.y));
        }
    }
    None
}

/// A screen rectangle in physical pixels.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Rect {
    pub x: i32,
    pub y: i32,
    pub w: i32,
    pub h: i32,
}

impl Rect {
    pub fn right(&self) -> i32 {
        self.x + self.w
    }

    pub fn bottom(&self) -> i32 {
        self.y + self.h
    }
}

/// Top-down 32bpp BGRA DIB. Serving as a GDI surface means the system cursor
/// can simply be drawn onto it, exactly like the old `BitBlt` pipeline did.
pub(super) struct Frame {
    mem: HDC,
    bitmap: HBITMAP,
    old: HGDIOBJ,
    bits: *mut u8,
    w: i32,
    h: i32,
}

unsafe impl Send for Frame {}

impl Frame {
    pub(super) fn new(w: i32, h: i32) -> Result<Self, String> {
        if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
            return Err(format!("bad capture size {w}x{h}"));
        }
        unsafe {
            let screen = GetDC(None);
            if screen.is_invalid() {
                return Err("GetDC failed".into());
            }
            let mem = CreateCompatibleDC(Some(screen));
            if mem.is_invalid() {
                ReleaseDC(None, screen);
                return Err("CreateCompatibleDC failed".into());
            }

            let mut info = BITMAPINFO::default();
            info.bmiHeader = BITMAPINFOHEADER {
                biSize: size_of::<BITMAPINFOHEADER>() as u32,
                biWidth: w,
                // Negative height: top-down rows, matching MF's RGB32 layout.
                biHeight: -h,
                biPlanes: 1,
                biBitCount: 32,
                biCompression: 0, // BI_RGB
                biSizeImage: (w * h * 4) as u32,
                ..Default::default()
            };
            let mut bits: *mut c_void = ptr::null_mut();
            let bitmap =
                match CreateDIBSection(Some(screen), &info, DIB_RGB_COLORS, &mut bits, None, 0) {
                    Ok(bitmap) if !bitmap.is_invalid() && !bits.is_null() => bitmap,
                    Ok(_) => {
                        let _ = DeleteDC(mem);
                        let _ = ReleaseDC(None, screen);
                        return Err("CreateDIBSection returned no pixels".into());
                    }
                    Err(e) => {
                        let _ = DeleteDC(mem);
                        let _ = ReleaseDC(None, screen);
                        return Err(format!("CreateDIBSection failed: {e}"));
                    }
                };
            let old = SelectObject(mem, HGDIOBJ(bitmap.0));
            SetStretchBltMode(mem, HALFTONE);
            ReleaseDC(None, screen);

            Ok(Self {
                mem,
                bitmap,
                old,
                bits: bits as *mut u8,
                w,
                h,
            })
        }
    }

    pub(super) fn dc(&self) -> HDC {
        self.mem
    }

    pub(super) fn size(&self) -> (i32, i32) {
        (self.w, self.h)
    }

    pub(super) fn pixels(&self) -> &[u8] {
        unsafe { std::slice::from_raw_parts(self.bits, (self.w * self.h * 4) as usize) }
    }

    pub(super) fn pixels_mut(&mut self) -> &mut [u8] {
        unsafe { std::slice::from_raw_parts_mut(self.bits, (self.w * self.h * 4) as usize) }
    }

    fn release(&mut self) {
        unsafe {
            if !self.mem.is_invalid() {
                if !self.old.is_invalid() {
                    SelectObject(self.mem, self.old);
                }
                let _ = DeleteDC(self.mem);
            }
            if !self.bitmap.is_invalid() {
                let _ = DeleteObject(HGDIOBJ(self.bitmap.0));
            }
        }
        self.mem = HDC::default();
        self.bitmap = Default::default();
        self.old = HGDIOBJ::default();
        self.bits = ptr::null_mut();
    }
}

impl Drop for Frame {
    fn drop(&mut self) {
        self.release();
    }
}

/// Paint the system cursor into `frame`, mapping screen pixels to frame pixels.
/// Returns where the icon was drawn so callers can restore that patch later.
pub(super) fn draw_cursor(
    dc: HDC,
    size: (i32, i32),
    src: Rect,
    cursor: Option<(i32, i32)>,
) -> Option<(i32, i32)> {
    let (fw, fh) = size;
    let (cx, cy) = cursor?;
    let mut ci = CURSORINFO {
        cbSize: size_of::<CURSORINFO>() as u32,
        ..Default::default()
    };
    unsafe {
        if GetCursorInfo(&mut ci).is_err()
            || ci.flags.0 & CURSOR_SHOWING.0 == 0
            || ci.hCursor.0.is_null()
        {
            return None;
        }
        let sx = fw as f64 / src.w as f64;
        let sy = fh as f64 / src.h as f64;
        let mut x = ((cx - src.x) as f64 * sx) as i32;
        let mut y = ((cy - src.y) as f64 * sy) as i32;

        let mut ii = ICONINFO::default();
        if GetIconInfo(HICON(ci.hCursor.0), &mut ii).is_ok() {
            x -= (ii.xHotspot as f64 * sx) as i32;
            y -= (ii.yHotspot as f64 * sy) as i32;
            if !ii.hbmMask.0.is_null() {
                let _ = DeleteObject(HGDIOBJ(ii.hbmMask.0));
            }
            if !ii.hbmColor.0.is_null() {
                let _ = DeleteObject(HGDIOBJ(ii.hbmColor.0));
            }
        }
        if x <= -64 || y <= -64 || x >= fw + 64 || y >= fh + 64 {
            return None;
        }
        let _ = DrawIconEx(dc, x, y, HICON(ci.hCursor.0), 0, 0, 0, None, DI_NORMAL);
        Some((x, y))
    }
}

/// GDI capture: one screen DC and one DIB live for the whole recording; a
/// frame is a single BitBlt (StretchBlt when the output size differs).
pub struct Grabber {
    screen: HDC,
    frame: Frame,
}

impl Grabber {
    pub fn new(w: i32, h: i32) -> Result<Self, String> {
        let frame = Frame::new(w, h)?;
        let screen = unsafe { GetDC(None) };
        if screen.is_invalid() {
            return Err("GetDC failed".into());
        }
        Ok(Self { screen, frame })
    }

    pub fn grab(&mut self, src: Rect, cursor: Option<(i32, i32)>) -> Result<(), String> {
        if src.w <= 0 || src.h <= 0 {
            return Err(format!("bad source rect {}x{}", src.w, src.h));
        }
        if !self.blit(src) {
            // A display topology change (docking, resolution, monitor removal)
            // invalidates the cached screen DC; rebuild once and retry.
            self.reset()?;
            if !self.blit(src) {
                return Err("BitBlt failed".into());
            }
        }
        let _ = draw_cursor(self.frame.dc(), self.frame.size(), src, cursor);
        Ok(())
    }

    pub fn pixels(&self) -> &[u8] {
        self.frame.pixels()
    }

    pub fn pixels_mut(&mut self) -> &mut [u8] {
        self.frame.pixels_mut()
    }

    fn reset(&mut self) -> Result<(), String> {
        let (w, h) = self.frame.size();
        unsafe {
            if !self.screen.is_invalid() {
                ReleaseDC(None, self.screen);
            }
            let screen = GetDC(None);
            if screen.is_invalid() {
                self.screen = HDC::default();
                return Err("GetDC failed".into());
            }
            self.screen = screen;
        }
        // A mode change can also invalidate the compatible bitmap.
        self.frame = Frame::new(w, h)?;
        Ok(())
    }

    fn blit(&self, src: Rect) -> bool {
        let (fw, fh) = self.frame.size();
        let rop = windows::Win32::Graphics::Gdi::ROP_CODE(SRCCOPY.0 | CAPTUREBLT.0);
        unsafe {
            if src.w == fw && src.h == fh {
                BitBlt(
                    self.frame.dc(),
                    0,
                    0,
                    fw,
                    fh,
                    Some(self.screen),
                    src.x,
                    src.y,
                    rop,
                )
                .is_ok()
            } else {
                StretchBlt(
                    self.frame.dc(),
                    0,
                    0,
                    fw,
                    fh,
                    Some(self.screen),
                    src.x,
                    src.y,
                    src.w,
                    src.h,
                    rop,
                )
                .as_bool()
            }
        }
    }
}

impl Drop for Grabber {
    fn drop(&mut self) {
        unsafe {
            if !self.screen.is_invalid() {
                ReleaseDC(None, self.screen);
            }
        }
        self.screen = HDC::default();
    }
}

/// The capture back end picked for one recording session.
pub enum Capture {
    Dxgi(DxgiGrabber),
    Gdi(Grabber),
    /// Real per-window capture through Windows Graphics Capture.
    Window(WindowCapture),
    /// Window-bound screen region: the DWM rectangle is re-read every frame,
    /// so the recording follows moves and resizes even without WGC.
    Bound(Grabber, u64),
}

impl Capture {
    /// Prefer Desktop Duplication and fall back to GDI when the machine or
    /// session cannot provide it (RDP, VMs, locked-down drivers). `exact`
    /// means every frame will be requested at the frame size; DXGI cannot
    /// rescale, so a scaled capture stays on GDI.
    pub fn new(w: i32, h: i32, region: Rect, exact: bool) -> Result<Self, String> {
        if exact && dxgi_enabled() {
            match DxgiGrabber::new(w, h, region) {
                Ok(g) => return Ok(Self::Dxgi(g)),
                Err(e) => winpaste_core::info!(">>> [REC] dxgi unavailable, using gdi: {}", e),
            }
        }
        Grabber::new(w, h).map(Self::Gdi)
    }

    /// Window capture: WGC first, then a GDI grabber bound to the window's
    /// DWM rectangle. `rect` is the selection at start and fixes the encoder
    /// size; later frames are stretched into that size when the window resizes.
    pub fn new_window(rect: Rect, hwnd: u64) -> Result<Self, String> {
        let w = rect.w - rect.w % 2;
        let h = rect.h - rect.h % 2;
        if w < 16 || h < 16 {
            return Err("window is too small to record".into());
        }
        if wgc_enabled() {
            match WindowCapture::new(hwnd, w, h) {
                Ok(g) => return Ok(Self::Window(g)),
                Err(e) => winpaste_core::info!(
                    ">>> [REC] wgc unavailable for window, using DWM-bound region: {}",
                    e
                ),
            }
        }
        let grabber = Grabber::new(w, h)?;
        Ok(Self::Bound(grabber, hwnd))
    }

    pub fn grab(&mut self, src: Rect, cursor: Option<(i32, i32)>) -> Result<(), String> {
        if let Self::Window(g) = self {
            return g.grab(cursor);
        }
        if let Self::Dxgi(g) = self {
            match g.grab(src, cursor) {
                Ok(()) => return Ok(()),
                Err(e) => {
                    // Do not throw away a running recording because the
                    // duplication died; the slower path still works.
                    winpaste_core::error!(">>> [REC] dxgi capture failed, switching to gdi: {}", e);
                    *self = Self::Gdi(Grabber::new(src.w, src.h)?);
                }
            }
        }
        match self {
            Self::Gdi(g) => g.grab(src, cursor),
            Self::Bound(g, _) => g.grab(src, cursor),
            Self::Dxgi(_) | Self::Window(_) => unreachable!(),
        }
    }

    pub fn pixels(&self) -> &[u8] {
        match self {
            Self::Dxgi(g) => g.pixels(),
            Self::Gdi(g) => g.pixels(),
            Self::Window(g) => g.pixels(),
            Self::Bound(g, _) => g.pixels(),
        }
    }

    pub fn pixels_mut(&mut self) -> &mut [u8] {
        match self {
            Self::Dxgi(g) => g.pixels_mut(),
            Self::Gdi(g) => g.pixels_mut(),
            Self::Window(g) => g.pixels_mut(),
            Self::Bound(g, _) => g.pixels_mut(),
        }
    }

    pub fn name(&self) -> &'static str {
        match self {
            Self::Dxgi(_) => "dxgi",
            Self::Gdi(_) => "gdi",
            Self::Window(_) => "wgc",
            Self::Bound(_, _) => "window-gdi",
        }
    }

    /// GDI has to pull every frame back through the display driver (and
    /// `CAPTUREBLT` makes that slower still), so the fallback runs at 30 fps:
    /// enough to stay real time instead of falling behind and dropping frames.
    pub fn max_fps(&self) -> u32 {
        match self {
            Self::Dxgi(_) => 120,
            Self::Gdi(_) => 30,
            Self::Window(_) => 60,
            Self::Bound(_, _) => 30,
        }
    }

    /// Physical DWM rectangle for window capture; None for region capture.
    pub fn window_rect(&self) -> Option<Rect> {
        match self {
            Self::Window(g) => match g.state() {
                WindowState::Closed => None,
                _ => window_capture::window_rect(self.hwnd()?),
            },
            Self::Bound(_, hwnd) => window_capture::window_rect(*hwnd),
            _ => None,
        }
    }

    pub fn hwnd(&self) -> Option<u64> {
        match self {
            Self::Window(g) => Some(g.hwnd()),
            Self::Bound(_, hwnd) => Some(*hwnd),
            _ => None,
        }
    }

    pub fn window_closed(&self) -> bool {
        match self {
            Self::Window(g) => g.state() == WindowState::Closed,
            Self::Bound(_, hwnd) => window_capture::window_state(*hwnd) == WindowState::Closed,
            _ => false,
        }
    }

    pub fn window_paused(&self) -> bool {
        match self {
            Self::Window(g) => g.state() == WindowState::Minimized,
            Self::Bound(_, hwnd) => window_capture::window_state(*hwnd) == WindowState::Minimized,
            _ => false,
        }
    }
}

fn wgc_enabled() -> bool {
    wgc_enabled_for(
        window_capture::os_build(),
        std::env::var("WINPASTE_REC_WGC").ok().as_deref(),
    )
}

fn wgc_enabled_for(build: u32, env: Option<&str>) -> bool {
    // WGC itself exists earlier, but excluding the control bar needs
    // WDA_EXCLUDEFROMCAPTURE, reliable only from Windows 10 2004. Older
    // systems fall back to the DWM-bound region so the HUD never leaks in.
    if build < 19041 {
        return false;
    }
    match env.unwrap_or_default().to_ascii_lowercase().as_str() {
        "0" | "false" | "off" | "no" => false,
        _ => true,
    }
}

fn dxgi_enabled() -> bool {
    match std::env::var("WINPASTE_REC_DXGI")
        .unwrap_or_default()
        .to_ascii_lowercase()
        .as_str()
    {
        "0" | "false" | "off" | "no" => false,
        _ => true,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn grabs_a_small_rect() {
        use_physical_pixels();
        let mut g = Grabber::new(64, 48).expect("grabber");
        g.grab(
            Rect {
                x: 0,
                y: 0,
                w: 64,
                h: 48,
            },
            Some((10, 10)),
        )
        .expect("grab");
        assert_eq!(g.pixels().len(), 64 * 48 * 4);
    }

    #[test]
    fn wgc_falls_back_before_windows_10_2004() {
        assert!(!wgc_enabled_for(19040, None));
        assert!(wgc_enabled_for(19041, None));
        assert!(wgc_enabled_for(22631, None));
        assert!(!wgc_enabled_for(22631, Some("0")));
        assert!(!wgc_enabled_for(22631, Some("off")));
    }
}
