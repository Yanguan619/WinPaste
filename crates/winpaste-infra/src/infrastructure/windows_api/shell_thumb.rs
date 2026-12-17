//! Shell thumbnails for files the panel shows: the same picture Explorer draws,
//! which is what gives a video its first frame. The Rust side runs it because
//! the shell's thumbnail factory is COM + icon decoding, not something the Go
//! panel process can reach without its own COM setup.

#[cfg(windows)]
use std::ffi::OsStr;
#[cfg(windows)]
use std::os::windows::ffi::OsStrExt;

/// 一张缩略图的 data URL；取不到就返回 None（调用方用占位图）。
#[cfg(windows)]
pub fn thumbnail_data_url(path: &str, size: i32) -> Option<String> {
    use windows::core::PCWSTR;
    use windows::Win32::Foundation::SIZE;
    use windows::Win32::Graphics::Gdi::{DeleteObject, HGDIOBJ};
    use windows::Win32::System::Com::{CoInitializeEx, CoUninitialize, COINIT_APARTMENTTHREADED};
    use windows::Win32::UI::Shell::{
        IShellItemImageFactory, SHCreateItemFromParsingName, SIIGBF_RESIZETOFIT,
        SIIGBF_THUMBNAILONLY,
    };

    if path.trim().is_empty() || !std::path::Path::new(path).exists() {
        return None;
    }

    unsafe {
        // 可能在任意线程调用，COM 要按线程初始化；已初始化过时返回 S_FALSE
        // 或 RPC_E_CHANGED_MODE，都不影响使用。
        let _ = CoInitializeEx(None, COINIT_APARTMENTTHREADED);
        let wide: Vec<u16> = OsStr::new(path)
            .encode_wide()
            .chain(std::iter::once(0))
            .collect();
        let factory: windows::core::Result<IShellItemImageFactory> =
            SHCreateItemFromParsingName(PCWSTR(wide.as_ptr()), None);
        let Ok(factory) = factory else {
            CoUninitialize();
            return None;
        };
        let hbmp = factory.GetImage(
            SIZE { cx: size, cy: size },
            SIIGBF_THUMBNAILONLY | SIIGBF_RESIZETOFIT,
        );
        let Ok(hbmp) = hbmp else {
            CoUninitialize();
            return None;
        };

        let png = hbitmap_to_png(hbmp);
        let _ = DeleteObject(HGDIOBJ(hbmp.0));
        CoUninitialize();

        png.map(|bytes| {
            use base64::Engine as _;
            format!(
                "data:image/png;base64,{}",
                base64::engine::general_purpose::STANDARD.encode(bytes)
            )
        })
    }
}

#[cfg(windows)]
unsafe fn hbitmap_to_png(hbmp: windows::Win32::Graphics::Gdi::HBITMAP) -> Option<Vec<u8>> {
    use windows::Win32::Graphics::Gdi::{
        GetDC, GetDIBits, GetObjectW, ReleaseDC, BITMAP, BITMAPINFO, BITMAPINFOHEADER, BI_RGB,
        DIB_RGB_COLORS, HDC, HGDIOBJ,
    };

    let mut bm = BITMAP::default();
    if GetObjectW(
        HGDIOBJ(hbmp.0),
        std::mem::size_of::<BITMAP>() as i32,
        Some(&mut bm as *mut BITMAP as *mut _),
    ) == 0
    {
        return None;
    }
    let (w, h) = (bm.bmWidth, bm.bmHeight);
    if w <= 0 || h <= 0 {
        return None;
    }

    let dc: HDC = GetDC(None);
    if dc.is_invalid() {
        return None;
    }

    let mut info = BITMAPINFO::default();
    info.bmiHeader.biSize = std::mem::size_of::<BITMAPINFOHEADER>() as u32;
    info.bmiHeader.biWidth = w;
    info.bmiHeader.biHeight = -h; // top-down
    info.bmiHeader.biPlanes = 1;
    info.bmiHeader.biBitCount = 32;
    info.bmiHeader.biCompression = BI_RGB.0;

    let mut buf = vec![0u8; (w * h * 4) as usize];
    let lines = GetDIBits(
        dc,
        hbmp,
        0,
        h as u32,
        Some(buf.as_mut_ptr() as *mut _),
        &mut info,
        DIB_RGB_COLORS,
    );
    ReleaseDC(None, dc);
    if lines == 0 {
        return None;
    }

    // BGRA → RGBA
    for px in buf.chunks_exact_mut(4) {
        px.swap(0, 2);
    }
    let img = image::RgbaImage::from_raw(w as u32, h as u32, buf)?;
    let mut png = Vec::new();
    image::DynamicImage::ImageRgba8(img)
        .write_to(&mut std::io::Cursor::new(&mut png), image::ImageFormat::Png)
        .ok()?;
    Some(png)
}

#[cfg(not(windows))]
pub fn thumbnail_data_url(_path: &str, _size: i32) -> Option<String> {
    None
}
