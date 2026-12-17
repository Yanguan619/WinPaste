//! Local text (Windows.Media.Ocr) and QR recognition for screenshots.
//!
//! The Go overlay owns the pixels: it writes the rendered selection to a temp
//! PNG and sends only the path, so no image data crosses the JSON link. Both
//! recognisers run on a dedicated MTA worker thread because WinRT OCR refuses
//! to run on the engine's UI/STA message-loop thread.

use std::path::{Path, PathBuf};

use crate::services::ipc::proto::{t as mt, Msg};

#[derive(Debug, Clone, Default)]
pub struct LangInfo {
    pub tag: String,
    pub display: String,
}

#[derive(Debug, Clone, Default)]
pub struct Word {
    pub text: String,
    pub x: i32,
    pub y: i32,
    pub w: i32,
    pub h: i32,
    pub line: i32,
}

#[derive(Debug, Clone, Default)]
pub struct OcrOutcome {
    pub text: String,
    pub words: Vec<Word>,
    pub width: u32,
    pub height: u32,
    /// Set when the requested language pack is missing and a fallback ran.
    pub warning: Option<String>,
}

/// Keeps the request path alive until the worker reports back, then removes it.
/// The UI wrote the file, but the engine is the last reader.
fn finish_with_temp(path: &Path) {
    let _ = std::fs::remove_file(path);
}

/// Pick the requested OCR language out of the installed packs. Exact tag wins;
/// then a more specific pack of the same language (`zh-CN` → `zh-Hans-CN`);
/// then the primary subtag (`zh-Hans-CN` → `zh-Hans` / `zh`).
pub fn select_language(requested: &str, available: &[String]) -> Option<String> {
    let want = requested.trim();
    if want.is_empty() {
        return available.first().cloned();
    }
    let want_lc = want.to_ascii_lowercase();
    for tag in available {
        if tag.to_ascii_lowercase() == want_lc {
            return Some(tag.clone());
        }
    }
    let mut best: Option<&String> = None;
    for tag in available {
        let low = tag.to_ascii_lowercase();
        if low.starts_with(&want_lc) || want_lc.starts_with(&low) {
            // Prefer the shortest matching tag so `zh` does not pick
            // `zh-Hant-TW` when `zh-Hans-CN` also matches.
            if best.map(|b| tag.len() < b.len()).unwrap_or(true) {
                best = Some(tag);
            }
        }
    }
    if best.is_some() {
        return best.cloned();
    }
    let want_primary = want_lc.split('-').next().unwrap_or(&want_lc);
    for tag in available {
        let low = tag.to_ascii_lowercase();
        let primary = low.split('-').next().unwrap_or(&low);
        if primary == want_primary {
            return Some(tag.clone());
        }
    }
    None
}

/// Scale an image to the OCR engine's maximum dimension, keeping its aspect
/// ratio. Returns (width, height, scale) where scale maps source → OCR pixels.
pub fn fit_to_max(w: u32, h: u32, max_dim: u32) -> (u32, u32, f64) {
    if w == 0 || h == 0 {
        return (0, 0, 1.0);
    }
    let max_dim = max_dim.max(64);
    let longest = w.max(h);
    if longest <= max_dim {
        return (w, h, 1.0);
    }
    let scale = max_dim as f64 / longest as f64;
    let nw = ((w as f64 * scale).round() as u32).max(1);
    let nh = ((h as f64 * scale).round() as u32).max(1);
    (nw, nh, scale)
}

/// Run one OCR request on an MTA thread and report the result over IPC.
pub fn spawn_recognize(path: PathBuf, lang: String, seq: i32) {
    let spawned = std::thread::Builder::new()
        .name("winpaste-ocr".into())
        .spawn(move || {
            let result = recognize_blocking(&path, &lang);
            finish_with_temp(&path);
            match result {
                Ok(outcome) => {
                    let words = outcome
                        .words
                        .into_iter()
                        .map(|w| crate::services::ipc::proto::OcrWord {
                            text: w.text,
                            x: w.x,
                            y: w.y,
                            w: w.w,
                            h: w.h,
                            line: w.line,
                        })
                        .collect();
                    crate::services::ipc::link::send(Msg {
                        t: mt::OCR_RESULT.to_string(),
                        seq,
                        text: outcome.text,
                        words,
                        w: outcome.width as i32,
                        h: outcome.height as i32,
                        warn: outcome.warning.unwrap_or_default(),
                        ..Default::default()
                    });
                }
                Err(e) => {
                    crate::services::ipc::link::send(Msg {
                        t: mt::OCR_RESULT.to_string(),
                        seq,
                        text: String::new(),
                        error: e,
                        ..Default::default()
                    });
                }
            }
        });
    if let Err(e) = spawned {
        winpaste_core::error!(">>> [OCR] cannot start worker: {}", e);
    }
}

/// Decode a QR code from a PNG path on a worker thread.
pub fn spawn_decode_qr(path: PathBuf, seq: i32) {
    let spawned = std::thread::Builder::new()
        .name("winpaste-qr".into())
        .spawn(move || {
            let result = decode_qr_blocking(&path);
            finish_with_temp(&path);
            match result {
                Ok(Some(text)) => crate::services::ipc::link::send(Msg {
                    t: mt::QR_RESULT.to_string(),
                    seq,
                    text,
                    ..Default::default()
                }),
                Ok(None) => crate::services::ipc::link::send(Msg {
                    t: mt::QR_RESULT.to_string(),
                    seq,
                    error: "未识别到二维码".to_string(),
                    ..Default::default()
                }),
                Err(e) => crate::services::ipc::link::send(Msg {
                    t: mt::QR_RESULT.to_string(),
                    seq,
                    error: e,
                    ..Default::default()
                }),
            }
        });
    if let Err(e) = spawned {
        winpaste_core::error!(">>> [QR] cannot start worker: {}", e);
    }
}

/// Installed OCR language packs, as `(tag, display name)`. Safe to call from
/// any thread; it only reads the WinRT language list.
pub fn available_languages() -> Vec<LangInfo> {
    #[cfg(windows)]
    {
        winrt::languages().unwrap_or_default()
    }
    #[cfg(not(windows))]
    {
        Vec::new()
    }
}

pub fn recognize_blocking(path: &Path, lang: &str) -> Result<OcrOutcome, String> {
    #[cfg(windows)]
    {
        winrt::recognize(path, lang)
    }
    #[cfg(not(windows))]
    {
        let _ = (path, lang);
        Err("Windows.Media.Ocr 仅在 Windows 上可用".to_string())
    }
}

pub fn decode_qr_blocking(path: &Path) -> Result<Option<String>, String> {
    let img = image::open(path)
        .map_err(|e| format!("读取图片失败：{}", e))?
        .to_luma8();
    let mut prepared = rqrr::PreparedImage::prepare(img);
    for grid in prepared.detect_grids() {
        if let Ok((_meta, content)) = grid.decode() {
            return Ok(Some(content));
        }
    }
    Ok(None)
}

#[cfg(windows)]
mod winrt {
    use super::{fit_to_max, select_language, LangInfo, OcrOutcome, Word};
    use std::path::Path;

    use windows::core::HSTRING;
    use windows::Globalization::Language;
    use windows::Graphics::Imaging::{BitmapAlphaMode, BitmapPixelFormat, SoftwareBitmap};
    use windows::Media::Ocr::OcrEngine;
    use windows::Security::Cryptography::CryptographicBuffer;
    use windows::Win32::System::WinRT::{RoInitialize, RoUninitialize, RO_INIT_MULTITHREADED};

    fn init_mta() -> bool {
        unsafe {
            // RPC_E_CHANGED_MODE (0x8001_0106) still means WinRT is usable on
            // this thread; only a genuine failure makes OCR hopeless.
            match RoInitialize(RO_INIT_MULTITHREADED) {
                Ok(()) => true,
                Err(e) => e.code().0 == 0x8001_0106u32 as i32,
            }
        }
    }

    pub fn languages() -> Result<Vec<LangInfo>, String> {
        if !init_mta() {
            return Err("WinRT 初始化失败".to_string());
        }
        let list = OcrEngine::AvailableRecognizerLanguages()
            .map_err(|e| format!("读取 OCR 语言失败：{}", e))?;
        let n = list.Size().unwrap_or(0);
        let mut out = Vec::with_capacity(n as usize);
        for i in 0..n {
            let Ok(lang) = list.GetAt(i) else { continue };
            out.push(LangInfo {
                tag: lang
                    .LanguageTag()
                    .map(|s| s.to_string())
                    .unwrap_or_default(),
                display: lang
                    .DisplayName()
                    .map(|s| s.to_string())
                    .unwrap_or_default(),
            });
        }
        Ok(out)
    }

    pub fn recognize(path: &Path, requested: &str) -> Result<OcrOutcome, String> {
        if !init_mta() {
            return Err("WinRT 初始化失败".to_string());
        }
        let max_dim = OcrEngine::MaxImageDimension().unwrap_or(8192);

        let src = image::open(path)
            .map_err(|e| format!("读取图片失败：{}", e))?
            .to_rgba8();
        let (sw, sh) = src.dimensions();
        if sw == 0 || sh == 0 {
            return Err("图片为空".to_string());
        }
        let (nw, nh, scale) = fit_to_max(sw, sh, max_dim);
        let rgba = if (nw, nh) != (sw, sh) {
            image::imageops::resize(&src, nw, nh, image::imageops::FilterType::Triangle)
        } else {
            src
        };

        let mut bgra = Vec::with_capacity((nw * nh * 4) as usize);
        for px in rgba.pixels() {
            bgra.push(px[2]);
            bgra.push(px[1]);
            bgra.push(px[0]);
            bgra.push(255);
        }
        let bitmap = SoftwareBitmap::CreateWithAlpha(
            BitmapPixelFormat::Bgra8,
            nw as i32,
            nh as i32,
            BitmapAlphaMode::Premultiplied,
        )
        .map_err(|e| format!("创建位图失败：{}", e))?;
        let buffer = CryptographicBuffer::CreateFromByteArray(&bgra)
            .map_err(|e| format!("创建缓冲区失败：{}", e))?;
        bitmap
            .CopyFromBuffer(&buffer)
            .map_err(|e| format!("写入位图失败：{}", e))?;

        let installed = languages()?;
        let tags: Vec<String> = installed.iter().map(|l| l.tag.clone()).collect();
        let (engine, warning) = match select_language(requested, &tags) {
            Some(tag) => {
                let engine = OcrEngine::TryCreateFromLanguage(&Language::CreateLanguage(&HSTRING::from(tag.clone())).map_err(|e| format!("语言无效：{}", e))?)
                    .map_err(|e| format!("创建 OCR 引擎失败（{}）：{}", tag, e))?;
                let fallback = !requested.trim().is_empty()
                    && tag.to_ascii_lowercase() != requested.trim().to_ascii_lowercase();
                let note = fallback.then(|| {
                    format!(
                        "未找到「{}」OCR 语言包，已改用「{}」。可在 Windows 设置 → 时间和语言 → 语言 中安装。",
                        requested.trim(),
                        tag
                    )
                });
                (engine, note)
            }
            None if requested.trim().is_empty() => {
                let engine = OcrEngine::TryCreateFromUserProfileLanguages()
                    .map_err(|_| "系统未安装任何 OCR 语言包".to_string())?;
                (engine, None)
            }
            None => {
                return Err(format!(
                    "未安装「{}」OCR 语言包，也没有可回退的语言。请到 Windows 设置 → 时间和语言 → 语言 安装。",
                    requested.trim()
                ))
            }
        };

        let result = engine
            .RecognizeAsync(&bitmap)
            .map_err(|e| format!("识别失败：{}", e))?
            .get()
            .map_err(|e| format!("识别失败：{}", e))?;
        let text = result.Text().map(|s| s.to_string()).unwrap_or_default();

        let mut words = Vec::new();
        if let Ok(lines) = result.Lines() {
            let n = lines.Size().unwrap_or(0);
            for i in 0..n {
                let Ok(line) = lines.GetAt(i) else { continue };
                let Ok(line_words) = line.Words() else {
                    continue;
                };
                let m = line_words.Size().unwrap_or(0);
                for j in 0..m {
                    let Ok(word) = line_words.GetAt(j) else {
                        continue;
                    };
                    let Ok(r) = word.BoundingRect() else { continue };
                    let inv = if scale > 0.0 { 1.0 / scale } else { 1.0 };
                    words.push(Word {
                        text: word.Text().map(|s| s.to_string()).unwrap_or_default(),
                        x: (r.X as f64 * inv).round() as i32,
                        y: (r.Y as f64 * inv).round() as i32,
                        w: (r.Width as f64 * inv).round() as i32,
                        h: (r.Height as f64 * inv).round() as i32,
                        line: i as i32,
                    });
                }
            }
        }

        unsafe { RoUninitialize() };
        Ok(OcrOutcome {
            text,
            words,
            width: sw,
            height: sh,
            warning,
        })
    }
}

#[cfg(test)]
mod tests {
    use super::{fit_to_max, select_language};

    #[test]
    fn exact_language_wins() {
        let installed = vec!["en-US".to_string(), "zh-Hans-CN".to_string()];
        assert_eq!(
            select_language("zh-Hans-CN", &installed).as_deref(),
            Some("zh-Hans-CN")
        );
    }

    #[test]
    fn region_falls_back_to_same_language() {
        let installed = vec!["en-US".to_string(), "zh-Hans-CN".to_string()];
        assert_eq!(
            select_language("zh-CN", &installed).as_deref(),
            Some("zh-Hans-CN")
        );
        assert_eq!(
            select_language("zh-Hans", &installed).as_deref(),
            Some("zh-Hans-CN")
        );
    }

    #[test]
    fn missing_language_is_none() {
        let installed = vec!["en-US".to_string()];
        assert_eq!(select_language("ja-JP", &installed), None);
    }

    #[test]
    fn scaling_keeps_aspect_ratio() {
        let (w, h, scale) = fit_to_max(8000, 4000, 4000);
        assert_eq!((w, h), (4000, 2000));
        assert!((scale - 0.5).abs() < 1e-9);
        assert_eq!(fit_to_max(100, 50, 4000), (100, 50, 1.0));
    }
}
