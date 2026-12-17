//! Windows Graphics Capture (WGC) for one application window.
//!
//! WGC records the window's own surface, not the desktop, so the result keeps
//! following the window when it moves, is covered by another app, or changes
//! size. Frames land on the GPU; we copy each one into a staging texture and
//! then into the recorder's top-down BGRA surface, so the encoder and cursor
//! overlay stay unchanged.
//!
//! The capture item/device are created once per session. A resize rebuilds the
//! frame pool, not the device, and the fixed encoder surface is filled with a
//! nearest-neighbour rescale (resizes are rare, so the CPU cost is irrelevant
//! compared with tearing the session down every frame).

use std::ffi::c_void;
use std::mem::size_of;

use windows::core::{factory, Interface};
use windows::Graphics::Capture::{
    Direct3D11CaptureFramePool, GraphicsCaptureItem, GraphicsCaptureSession,
};
use windows::Graphics::DirectX::Direct3D11::IDirect3DDevice;
use windows::Graphics::DirectX::DirectXPixelFormat;
use windows::Graphics::SizeInt32;
use windows::Win32::Foundation::{HMODULE, HWND, RECT};
use windows::Win32::Graphics::Direct3D::{
    D3D_DRIVER_TYPE_HARDWARE, D3D_DRIVER_TYPE_WARP, D3D_FEATURE_LEVEL, D3D_FEATURE_LEVEL_10_0,
    D3D_FEATURE_LEVEL_10_1, D3D_FEATURE_LEVEL_11_0,
};
use windows::Win32::Graphics::Direct3D11::{
    D3D11CreateDevice, ID3D11Device, ID3D11DeviceContext, ID3D11Texture2D, D3D11_CPU_ACCESS_READ,
    D3D11_CREATE_DEVICE_BGRA_SUPPORT, D3D11_MAPPED_SUBRESOURCE, D3D11_MAP_READ, D3D11_SDK_VERSION,
    D3D11_TEXTURE2D_DESC, D3D11_USAGE_STAGING,
};
use windows::Win32::Graphics::Dwm::{DwmGetWindowAttribute, DWMWA_EXTENDED_FRAME_BOUNDS};
use windows::Win32::Graphics::Dxgi::Common::{DXGI_FORMAT_B8G8R8A8_UNORM, DXGI_SAMPLE_DESC};
use windows::Win32::Graphics::Dxgi::IDXGIDevice;
use windows::Win32::System::WinRT::Direct3D11::{
    CreateDirect3D11DeviceFromDXGIDevice, IDirect3DDxgiInterfaceAccess,
};
use windows::Win32::System::WinRT::Graphics::Capture::IGraphicsCaptureItemInterop;
use windows::Win32::UI::WindowsAndMessaging::{IsIconic, IsWindow};

use super::capture::{Frame, Rect};

#[repr(C)]
struct OsVersionInfo {
    size: u32,
    major: u32,
    minor: u32,
    build: u32,
    platform: u32,
    csd: [u16; 128],
}

#[link(name = "ntdll")]
extern "system" {
    fn RtlGetVersion(info: *mut OsVersionInfo) -> i32;
}

/// Real OS build from ntdll. GetVersionEx lies without an app manifest, and
/// WDA_EXCLUDEFROMCAPTURE only became reliable in Windows 10 2004 (19041).
pub fn os_build() -> u32 {
    let mut info = OsVersionInfo {
        size: std::mem::size_of::<OsVersionInfo>() as u32,
        major: 0,
        minor: 0,
        build: 0,
        platform: 0,
        csd: [0; 128],
    };
    let status = unsafe { RtlGetVersion(&mut info) };
    if status == 0 {
        info.build
    } else {
        0
    }
}

/// Current state of the captured window.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum WindowState {
    Alive,
    Minimized,
    Closed,
}

/// Physical DWM frame bounds of a window, excluding the invisible resize
/// border on Windows 10/11.
pub fn window_rect(hwnd: u64) -> Option<Rect> {
    let hwnd = HWND(hwnd as *mut c_void);
    if unsafe { IsWindow(Some(hwnd)).0 } == 0 {
        return None;
    }
    let mut r = RECT::default();
    let hr = unsafe {
        DwmGetWindowAttribute(
            hwnd,
            DWMWA_EXTENDED_FRAME_BOUNDS,
            &mut r as *mut RECT as *mut c_void,
            size_of::<RECT>() as u32,
        )
    };
    if hr.is_err() {
        unsafe { windows::Win32::UI::WindowsAndMessaging::GetWindowRect(hwnd, &mut r) }.ok()?;
    }
    let w = r.right - r.left;
    let h = r.bottom - r.top;
    if w < 16 || h < 16 {
        return None;
    }
    Some(Rect {
        x: r.left,
        y: r.top,
        w,
        h,
    })
}

pub fn window_state(hwnd: u64) -> WindowState {
    let hwnd = HWND(hwnd as *mut c_void);
    if unsafe { IsWindow(Some(hwnd)).0 } == 0 {
        return WindowState::Closed;
    }
    if unsafe { IsIconic(hwnd).0 } != 0 {
        return WindowState::Minimized;
    }
    WindowState::Alive
}

pub struct WindowCapture {
    hwnd: u64,
    device: ID3D11Device,
    ctx: ID3D11DeviceContext,
    pool: Direct3D11CaptureFramePool,
    session: GraphicsCaptureSession,
    staging: ID3D11Texture2D,
    src_w: i32,
    src_h: i32,
    out: Frame,
}

unsafe impl Send for WindowCapture {}

impl WindowCapture {
    pub fn new(hwnd: u64, out_w: i32, out_h: i32) -> Result<Self, String> {
        if hwnd == 0 {
            return Err("window handle is zero".into());
        }
        // WinRT capture objects are COM; the worker thread is fresh, so give
        // it an MTA apartment before activating any of them.
        unsafe {
            let _ = windows::Win32::System::WinRT::RoInitialize(
                windows::Win32::System::WinRT::RO_INIT_MULTITHREADED,
            );
        }
        let (device, ctx) = create_device()?;
        let dxgi: IDXGIDevice = device.cast().map_err(|e| format!("IDXGIDevice: {e}"))?;
        let inspectable = unsafe { CreateDirect3D11DeviceFromDXGIDevice(&dxgi) }
            .map_err(|e| format!("CreateDirect3D11DeviceFromDXGIDevice: {e}"))?;
        let d3d_device: IDirect3DDevice = inspectable
            .cast()
            .map_err(|e| format!("IDirect3DDevice: {e}"))?;

        let interop: IGraphicsCaptureItemInterop =
            factory::<GraphicsCaptureItem, IGraphicsCaptureItemInterop>()
                .map_err(|e| format!("capture interop: {e}"))?;
        let item: GraphicsCaptureItem =
            unsafe { interop.CreateForWindow(HWND(hwnd as *mut c_void)) }
                .map_err(|e| format!("CreateForWindow: {e}"))?;
        let size = item.Size().map_err(|e| format!("item.Size: {e}"))?;
        if size.Width <= 0 || size.Height <= 0 {
            return Err("window has no visible size".into());
        }

        let pool = Direct3D11CaptureFramePool::CreateFreeThreaded(
            &d3d_device,
            DirectXPixelFormat::B8G8R8A8UIntNormalized,
            3,
            SizeInt32 {
                Width: size.Width,
                Height: size.Height,
            },
        )
        .map_err(|e| format!("CreateFreeThreaded: {e}"))?;
        let session = pool
            .CreateCaptureSession(&item)
            .map_err(|e| format!("CreateCaptureSession: {e}"))?;
        // The recorder composites the cursor itself (with the same hot spot
        // math as the GDI path); the capture border is never wanted in a video.
        let _ = session.SetIsCursorCaptureEnabled(false);
        let _ = session.SetIsBorderRequired(false);
        session
            .StartCapture()
            .map_err(|e| format!("StartCapture: {e}"))?;

        let (src_w, src_h) = (size.Width, size.Height);
        let staging = create_staging(&device, src_w, src_h)?;
        let out = Frame::new(out_w, out_h)?;
        winpaste_core::info!(
            ">>> [REC] wgc window {}x{} -> {}x{}",
            src_w,
            src_h,
            out_w,
            out_h
        );
        Ok(Self {
            hwnd,
            device,
            ctx,
            pool,
            session,
            staging,
            src_w,
            src_h,
            out,
        })
    }

    pub fn state(&self) -> WindowState {
        window_state(self.hwnd)
    }

    pub fn hwnd(&self) -> u64 {
        self.hwnd
    }

    pub fn pixels(&self) -> &[u8] {
        self.out.pixels()
    }

    pub fn pixels_mut(&mut self) -> &mut [u8] {
        self.out.pixels_mut()
    }

    pub fn grab(&mut self, cursor: Option<(i32, i32)>) -> Result<(), String> {
        if self.state() != WindowState::Alive {
            return Ok(());
        }
        let frame = match self.pool.TryGetNextFrame() {
            Ok(frame) => frame,
            // A static window may not produce a frame on every tick; keeping
            // the previous image is both correct and what the DXGI path does.
            Err(_) => return Ok(()),
        };
        let content = frame
            .ContentSize()
            .map_err(|e| format!("ContentSize: {e}"))?;
        if content.Width <= 0 || content.Height <= 0 {
            return Ok(());
        }
        if content.Width != self.src_w || content.Height != self.src_h {
            self.src_w = content.Width;
            self.src_h = content.Height;
            self.staging = create_staging(&self.device, self.src_w, self.src_h)?;
        }
        let surface = frame.Surface().map_err(|e| format!("frame.Surface: {e}"))?;
        let access: IDirect3DDxgiInterfaceAccess = surface
            .cast()
            .map_err(|e| format!("IDirect3DDxgiInterfaceAccess: {e}"))?;
        let texture: ID3D11Texture2D =
            unsafe { access.GetInterface() }.map_err(|e| format!("GetInterface texture: {e}"))?;
        unsafe {
            self.ctx
                .CopySubresourceRegion(&self.staging, 0, 0, 0, 0, &texture, 0, None);
        }
        let mut mapped = D3D11_MAPPED_SUBRESOURCE::default();
        unsafe {
            self.ctx
                .Map(&self.staging, 0, D3D11_MAP_READ, 0, Some(&mut mapped))
                .map_err(|e| format!("Map staging: {e}"))?;
        }
        let src = unsafe {
            std::slice::from_raw_parts(
                mapped.pData as *const u8,
                mapped.RowPitch as usize * self.src_h as usize,
            )
        };
        self.blit_to_out(src, mapped.RowPitch as usize);
        unsafe {
            let _ = self.ctx.Unmap(&self.staging, 0);
        }
        let out_size = self.out.size();
        let src_rect = window_rect(self.hwnd).unwrap_or(Rect {
            x: 0,
            y: 0,
            w: out_size.0,
            h: out_size.1,
        });
        super::capture::draw_cursor(self.out.dc(), out_size, src_rect, cursor);
        Ok(())
    }

    fn blit_to_out(&mut self, src: &[u8], pitch: usize) {
        let (ow, oh) = self.out.size();
        let dst = self.out.pixels_mut();
        if self.src_w == ow && self.src_h == oh {
            let row = (ow as usize * 4).min(pitch);
            for y in 0..oh as usize {
                let s = y * pitch;
                let d = y * ow as usize * 4;
                dst[d..d + row].copy_from_slice(&src[s..s + row]);
            }
            return;
        }
        // Nearest-neighbour keeps resizes cheap and avoids pulling in a
        // scaling dependency just for the rare drag-resize frame.
        for y in 0..oh as usize {
            let sy = (y as f64 * self.src_h as f64 / oh as f64) as usize;
            let srow = sy * pitch;
            let drow = y * ow as usize * 4;
            for x in 0..ow as usize {
                let sx = (x as f64 * self.src_w as f64 / ow as f64) as usize;
                let s = srow + sx * 4;
                let d = drow + x * 4;
                dst[d..d + 4].copy_from_slice(&src[s..s + 4]);
            }
        }
    }
}

fn create_device() -> Result<(ID3D11Device, ID3D11DeviceContext), String> {
    let levels = [
        D3D_FEATURE_LEVEL_11_0,
        D3D_FEATURE_LEVEL_10_1,
        D3D_FEATURE_LEVEL_10_0,
    ];
    for driver in [D3D_DRIVER_TYPE_HARDWARE, D3D_DRIVER_TYPE_WARP] {
        let mut device: Option<ID3D11Device> = None;
        let mut ctx: Option<ID3D11DeviceContext> = None;
        let mut level = D3D_FEATURE_LEVEL::default();
        let result = unsafe {
            D3D11CreateDevice(
                None,
                driver,
                HMODULE::default(),
                D3D11_CREATE_DEVICE_BGRA_SUPPORT,
                Some(&levels),
                D3D11_SDK_VERSION,
                Some(&mut device),
                Some(&mut level),
                Some(&mut ctx),
            )
        };
        if result.is_ok() {
            if let (Some(device), Some(ctx)) = (device, ctx) {
                return Ok((device, ctx));
            }
        }
    }
    Err("D3D11CreateDevice failed for WGC".into())
}

fn create_staging(device: &ID3D11Device, w: i32, h: i32) -> Result<ID3D11Texture2D, String> {
    let desc = D3D11_TEXTURE2D_DESC {
        Width: w as u32,
        Height: h as u32,
        MipLevels: 1,
        ArraySize: 1,
        Format: DXGI_FORMAT_B8G8R8A8_UNORM,
        SampleDesc: DXGI_SAMPLE_DESC {
            Count: 1,
            Quality: 0,
        },
        Usage: D3D11_USAGE_STAGING,
        BindFlags: 0,
        CPUAccessFlags: D3D11_CPU_ACCESS_READ.0 as u32,
        MiscFlags: 0,
    };
    let mut texture: Option<ID3D11Texture2D> = None;
    unsafe {
        device
            .CreateTexture2D(&desc, None, Some(&mut texture))
            .map_err(|e| format!("CreateTexture2D: {e}"))?;
    }
    texture.ok_or_else(|| "CreateTexture2D returned nothing".to_string())
}

impl Drop for WindowCapture {
    fn drop(&mut self) {
        let _ = self.session.Close();
        let _ = self.pool.Close();
    }
}
