//! DXGI Desktop Duplication capture.
//!
//! The desktop compositor hands us the finished frame as a GPU texture, so a
//! frame costs one `CopySubresourceRegion` of the recorded rectangle plus one
//! mapped read. That is what makes a real 60 fps recording possible: GDI
//! `BitBlt` has to read back the whole surface through the display driver each
//! time and tops out well below 60 Hz on large regions.
//!
//! One twist drives the design: the compositor only produces a new frame when
//! the desktop changes, and the duplicated image never contains the mouse
//! pointer. A cursor moving over a static page therefore produces no frames at
//! all, yet the auto-zoom camera still has to pan. So the latest desktop image
//! is kept in a GPU texture of its own; every encoder frame re-crops that
//! texture, whether or not the acquire found something new.

use std::ptr;

use windows::core::Interface;
use windows::Win32::Foundation::{HMODULE, RECT};
use windows::Win32::Graphics::Direct3D::{
    D3D_DRIVER_TYPE_UNKNOWN, D3D_FEATURE_LEVEL, D3D_FEATURE_LEVEL_10_0, D3D_FEATURE_LEVEL_10_1,
    D3D_FEATURE_LEVEL_11_0,
};
use windows::Win32::Graphics::Direct3D11::{
    D3D11CreateDevice, ID3D11Device, ID3D11DeviceContext, ID3D11Texture2D, D3D11_BOX,
    D3D11_CPU_ACCESS_READ, D3D11_CREATE_DEVICE_BGRA_SUPPORT, D3D11_MAPPED_SUBRESOURCE,
    D3D11_MAP_READ, D3D11_SDK_VERSION, D3D11_TEXTURE2D_DESC, D3D11_USAGE_DEFAULT,
    D3D11_USAGE_STAGING,
};
use windows::Win32::Graphics::Dxgi::Common::{
    DXGI_FORMAT_B8G8R8A8_UNORM, DXGI_MODE_ROTATION_IDENTITY, DXGI_SAMPLE_DESC,
};
use windows::Win32::Graphics::Dxgi::{
    CreateDXGIFactory1, IDXGIAdapter1, IDXGIFactory1, IDXGIOutput, IDXGIOutput1,
    IDXGIOutputDuplication, IDXGIResource, DXGI_ERROR_ACCESS_LOST, DXGI_ERROR_WAIT_TIMEOUT,
    DXGI_OUTDUPL_FRAME_INFO,
};

use super::capture::{draw_cursor, Frame, Rect};

/// Wait at least this long for the very first frame: a static desktop would
/// otherwise hand back an empty buffer.
const FIRST_FRAME_TIMEOUT_MS: u32 = 250;

enum Acquired {
    Fresh,
    Cached,
    Lost,
}

pub struct DxgiGrabber {
    device: ID3D11Device,
    ctx: ID3D11DeviceContext,
    dupl: IDXGIOutputDuplication,
    /// Desktop coordinates of the duplicated output, physical pixels.
    bounds: RECT,
    /// Latest full desktop image on the GPU.
    desktop: Option<ID3D11Texture2D>,
    desktop_size: (u32, u32),
    staging: ID3D11Texture2D,
    frame: Frame,
    /// Only the first acquire waits; a later one must never stall the loop.
    first_acquire: bool,
}

impl DxgiGrabber {
    /// `region` is the whole selection; the output containing it is duplicated
    /// and every frame crops the (possibly smaller) camera window out of it.
    pub fn new(w: i32, h: i32, region: Rect) -> Result<Self, String> {
        if w <= 0 || h <= 0 {
            return Err(format!("bad capture size {w}x{h}"));
        }
        let (adapter, output, bounds) = pick_output(region)?;
        let (device, ctx) = create_device(&adapter)?;
        let dupl = {
            let output1: IDXGIOutput1 = output.cast().map_err(|e| format!("IDXGIOutput1: {e}"))?;
            unsafe { output1.DuplicateOutput(&device) }
                .map_err(|e| format!("DuplicateOutput: {e}"))?
        };

        let desc = unsafe { dupl.GetDesc() };
        let format = desc.ModeDesc.Format;
        if format != DXGI_FORMAT_B8G8R8A8_UNORM {
            return Err(format!("unsupported desktop format {:?}", format));
        }
        if desc.Rotation != DXGI_MODE_ROTATION_IDENTITY {
            // The duplicated surface is un-rotated; cropping by desktop
            // coordinates would need the rotation undone. GDI handles it.
            return Err(format!("rotated desktop {:?}", desc.Rotation));
        }

        let frame = Frame::new(w, h)?;
        let staging = create_texture(
            &device,
            w as u32,
            h as u32,
            D3D11_USAGE_STAGING,
            D3D11_CPU_ACCESS_READ.0 as u32,
        )?;
        winpaste_core::info!(
            ">>> [REC] dxgi duplication {}x{} at ({}, {})",
            bounds.right - bounds.left,
            bounds.bottom - bounds.top,
            bounds.left,
            bounds.top
        );
        Ok(Self {
            device,
            ctx,
            dupl,
            bounds,
            desktop: None,
            desktop_size: (0, 0),
            staging,
            frame,
            first_acquire: true,
        })
    }

    pub fn grab(&mut self, src: Rect, cursor: Option<(i32, i32)>) -> Result<(), String> {
        let (fw, fh) = self.frame.size();
        if src.w != fw || src.h != fh {
            return Err(format!(
                "dxgi frame {}x{} does not match capture {}x{}",
                fw, fh, src.w, src.h
            ));
        }
        if src.x < self.bounds.left
            || src.y < self.bounds.top
            || src.right() > self.bounds.right
            || src.bottom() > self.bounds.bottom
        {
            // The selection moved to another monitor (or a resolution change
            // shrank this one); GDI can still cover it.
            return Err("capture rect left the duplicated output".into());
        }

        match self.acquire()? {
            Acquired::Fresh | Acquired::Cached => {
                if self.desktop.is_some() {
                    self.copy_crop(src)?;
                }
                let _ = draw_cursor(self.frame.dc(), self.frame.size(), src, cursor);
            }
            Acquired::Lost => self.rebuild(src)?,
        }
        Ok(())
    }

    pub fn pixels(&self) -> &[u8] {
        self.frame.pixels()
    }

    pub fn pixels_mut(&mut self) -> &mut [u8] {
        self.frame.pixels_mut()
    }

    fn acquire(&mut self) -> Result<Acquired, String> {
        let timeout = if self.first_acquire {
            self.first_acquire = false;
            FIRST_FRAME_TIMEOUT_MS
        } else {
            0
        };
        let mut info = DXGI_OUTDUPL_FRAME_INFO::default();
        let mut resource: Option<IDXGIResource> = None;
        match unsafe {
            self.dupl
                .AcquireNextFrame(timeout, &mut info, &mut resource)
        } {
            Ok(()) => {}
            Err(e) if e.code() == DXGI_ERROR_WAIT_TIMEOUT => return Ok(Acquired::Cached),
            Err(e) if e.code() == DXGI_ERROR_ACCESS_LOST => return Ok(Acquired::Lost),
            Err(e) => return Err(format!("AcquireNextFrame: {e}")),
        }

        let mut copied = Err("duplication returned no texture".to_string());
        if let Some(resource) = resource {
            copied = self.stash_desktop(&resource);
        }
        // The frame has to be released even if the copy failed, otherwise the
        // duplication stops producing frames.
        let _ = unsafe { self.dupl.ReleaseFrame() };
        copied?;
        Ok(Acquired::Fresh)
    }

    /// Keep a private copy of the desktop: the duplicated resource is
    /// invalidated by `ReleaseFrame`.
    fn stash_desktop(&mut self, resource: &IDXGIResource) -> Result<(), String> {
        let texture: ID3D11Texture2D = resource
            .cast()
            .map_err(|e| format!("desktop texture: {e}"))?;
        let mut desc = D3D11_TEXTURE2D_DESC::default();
        unsafe { texture.GetDesc(&mut desc) };
        if self.desktop.is_none() || self.desktop_size != (desc.Width, desc.Height) {
            self.desktop = Some(create_texture(
                &self.device,
                desc.Width,
                desc.Height,
                D3D11_USAGE_DEFAULT,
                0,
            )?);
            self.desktop_size = (desc.Width, desc.Height);
        }
        if let Some(desktop) = self.desktop.as_ref() {
            unsafe { self.ctx.CopyResource(desktop, &texture) };
        }
        Ok(())
    }

    fn copy_crop(&mut self, src: Rect) -> Result<(), String> {
        let desktop = self
            .desktop
            .as_ref()
            .ok_or_else(|| "no desktop image yet".to_string())?;
        let bx = (src.x - self.bounds.left) as u32;
        let by = (src.y - self.bounds.top) as u32;
        let region = D3D11_BOX {
            left: bx,
            top: by,
            front: 0,
            right: bx + src.w as u32,
            bottom: by + src.h as u32,
            back: 1,
        };
        unsafe {
            self.ctx
                .CopySubresourceRegion(&self.staging, 0, 0, 0, 0, desktop, 0, Some(&region));
        }
        self.read_staging()
    }

    fn read_staging(&mut self) -> Result<(), String> {
        let mut mapped = D3D11_MAPPED_SUBRESOURCE::default();
        unsafe {
            self.ctx
                .Map(&self.staging, 0, D3D11_MAP_READ, 0, Some(&mut mapped))
                .map_err(|e| format!("map staging: {e}"))?;
        }
        if mapped.pData.is_null() {
            let _ = unsafe { self.ctx.Unmap(&self.staging, 0) };
            return Err("staging map returned no data".into());
        }
        let (fw, fh) = self.frame.size();
        let row = (fw * 4) as usize;
        let pitch = mapped.RowPitch as usize;
        let source = mapped.pData as *const u8;
        let pixels = self.frame.pixels_mut();
        for r in 0..fh as usize {
            unsafe {
                ptr::copy_nonoverlapping(
                    source.add(r * pitch),
                    pixels.as_mut_ptr().add(r * row),
                    row,
                );
            }
        }
        let _ = unsafe { self.ctx.Unmap(&self.staging, 0) };
        Ok(())
    }

    /// Access lost means the desktop changed underneath us (resolution,
    /// monitor, secure desktop). Rebuild the duplication and retry next tick.
    fn rebuild(&mut self, src: Rect) -> Result<(), String> {
        winpaste_core::info!(">>> [REC] dxgi access lost, re-acquiring");
        let region = Rect {
            x: self.bounds.left,
            y: self.bounds.top,
            w: self.bounds.right - self.bounds.left,
            h: self.bounds.bottom - self.bounds.top,
        };
        let (adapter, output, bounds) = pick_output(region)?;
        let (device, ctx) = create_device(&adapter)?;
        let output1: IDXGIOutput1 = output.cast().map_err(|e| format!("IDXGIOutput1: {e}"))?;
        let dupl = unsafe { output1.DuplicateOutput(&device) }
            .map_err(|e| format!("DuplicateOutput: {e}"))?;
        let staging = create_texture(
            &device,
            src.w as u32,
            src.h as u32,
            D3D11_USAGE_STAGING,
            D3D11_CPU_ACCESS_READ.0 as u32,
        )?;
        self.device = device;
        self.ctx = ctx;
        self.dupl = dupl;
        self.bounds = bounds;
        self.desktop = None;
        self.desktop_size = (0, 0);
        self.staging = staging;
        self.first_acquire = true;
        Ok(())
    }
}

fn create_texture(
    device: &ID3D11Device,
    w: u32,
    h: u32,
    usage: windows::Win32::Graphics::Direct3D11::D3D11_USAGE,
    cpu_read: u32,
) -> Result<ID3D11Texture2D, String> {
    let desc = D3D11_TEXTURE2D_DESC {
        Width: w,
        Height: h,
        MipLevels: 1,
        ArraySize: 1,
        Format: DXGI_FORMAT_B8G8R8A8_UNORM,
        SampleDesc: DXGI_SAMPLE_DESC {
            Count: 1,
            Quality: 0,
        },
        Usage: usage,
        BindFlags: 0,
        CPUAccessFlags: cpu_read,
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

fn create_device(adapter: &IDXGIAdapter1) -> Result<(ID3D11Device, ID3D11DeviceContext), String> {
    let levels = [
        D3D_FEATURE_LEVEL_11_0,
        D3D_FEATURE_LEVEL_10_1,
        D3D_FEATURE_LEVEL_10_0,
    ];
    let mut device: Option<ID3D11Device> = None;
    let mut ctx: Option<ID3D11DeviceContext> = None;
    let mut level = D3D_FEATURE_LEVEL::default();
    unsafe {
        D3D11CreateDevice(
            adapter,
            D3D_DRIVER_TYPE_UNKNOWN,
            HMODULE::default(),
            D3D11_CREATE_DEVICE_BGRA_SUPPORT,
            Some(&levels),
            D3D11_SDK_VERSION,
            Some(&mut device),
            Some(&mut level),
            Some(&mut ctx),
        )
        .map_err(|e| format!("D3D11CreateDevice: {e}"))?;
    }
    match (device, ctx) {
        (Some(device), Some(ctx)) => Ok((device, ctx)),
        _ => Err("D3D11CreateDevice returned nothing".into()),
    }
}

/// Find the output that contains the whole selection. A selection spanning
/// monitors is left to the GDI back end.
fn pick_output(region: Rect) -> Result<(IDXGIAdapter1, IDXGIOutput, RECT), String> {
    let factory: IDXGIFactory1 =
        unsafe { CreateDXGIFactory1() }.map_err(|e| format!("CreateDXGIFactory1: {e}"))?;
    let mut index = 0;
    loop {
        let adapter = match unsafe { factory.EnumAdapters1(index) } {
            Ok(adapter) => adapter,
            Err(_) => break,
        };
        index += 1;
        let mut out_index = 0;
        loop {
            let output = match unsafe { adapter.EnumOutputs(out_index) } {
                Ok(output) => output,
                Err(_) => break,
            };
            out_index += 1;
            let desc = match unsafe { output.GetDesc() } {
                Ok(desc) => desc,
                Err(_) => continue,
            };
            if desc.AttachedToDesktop.0 == 0 {
                continue;
            }
            let r = desc.DesktopCoordinates;
            if region.x >= r.left
                && region.y >= r.top
                && region.right() <= r.right
                && region.bottom() <= r.bottom
            {
                return Ok((adapter, output, r));
            }
        }
    }
    Err("no output contains the selection".into())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::services::recorder::capture::use_physical_pixels;

    #[test]
    fn duplicates_the_desktop() {
        use_physical_pixels();
        let region = Rect {
            x: 0,
            y: 0,
            w: 64,
            h: 48,
        };
        let mut g = DxgiGrabber::new(64, 48, region).expect("dxgi duplication");
        g.grab(region, Some((10, 10))).expect("first frame");
        assert_eq!(g.pixels().len(), 64 * 48 * 4);
        // A static desktop times out, but the cached desktop image must still
        // be cropped for the encoder's 60 fps timeline.
        g.grab(region, Some((12, 12))).expect("cached frame");
        assert_eq!(g.pixels().len(), 64 * 48 * 4);
    }
}
