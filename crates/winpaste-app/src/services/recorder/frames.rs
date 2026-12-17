//! MP4 -> RGB frame reader shared by the GIF/WebP exporters and the MP4
//! retimer.
//!
//! Media Foundation's RGB conversion path is unreliable on some drivers (it
//! can hand back zero chroma), so the decoder always produces native NV12 and
//! the conversion to RGBA happens here in Rust.

use std::path::Path;
use std::ptr;

use image::RgbaImage;
use windows::core::{Interface, PCWSTR};
use windows::Win32::Media::MediaFoundation::{
    IMF2DBuffer, IMFAttributes, IMFMediaType, IMFSample, IMFSourceReader, MFAudioFormat_PCM,
    MFCreateMediaType, MFCreateSourceReaderFromURL, MFMediaType_Audio, MFMediaType_Video,
    MFVideoFormat_NV12, MFVideoInterlace_Progressive, MF_MT_AUDIO_AVG_BYTES_PER_SECOND,
    MF_MT_AUDIO_BITS_PER_SAMPLE, MF_MT_AUDIO_BLOCK_ALIGNMENT, MF_MT_AUDIO_NUM_CHANNELS,
    MF_MT_AUDIO_SAMPLES_PER_SECOND, MF_MT_DEFAULT_STRIDE, MF_MT_FRAME_SIZE, MF_MT_INTERLACE_MODE,
    MF_MT_MAJOR_TYPE, MF_MT_SUBTYPE, MF_SOURCE_READERF_CURRENTMEDIATYPECHANGED,
    MF_SOURCE_READERF_ENDOFSTREAM, MF_SOURCE_READER_ALL_STREAMS,
    MF_SOURCE_READER_FIRST_AUDIO_STREAM, MF_SOURCE_READER_FIRST_VIDEO_STREAM,
};

pub struct DecodedFrame {
    pub image: RgbaImage,
    /// Sample time and duration in 100 ns ticks.
    pub time: i64,
    pub duration: i64,
}

/// A decoded NV12 sample that has not been converted to RGBA yet. GIF/WebP
/// exporters sample at 10 fps, so converting every 60/90 fps source frame
/// would waste most of the save time.
pub struct RawFrame {
    sample: IMFSample,
    width: u32,
    height: u32,
    stride: i32,
    /// Sample time and duration in 100 ns ticks.
    pub time: i64,
    pub duration: i64,
}

impl RawFrame {
    pub fn to_rgba(&self) -> Result<RgbaImage, String> {
        let (w, h) = (self.width as usize, self.height as usize);
        self.convert(self.width, self.height, |planes| {
            nv12_to_rgba(&planes, w, h)
        })
    }

    /// Convert straight to the export size. GIF/WebP cap the width at 1280,
    /// and `image`'s Triangle resize was measured as the slowest part of a
    /// GIF save (about 1 s for 24 1080p frames), so the box filter runs during
    /// the NV12 conversion and no full-size RGBA frame is ever materialized.
    pub fn to_rgba_sized(&self, dw: u32, dh: u32) -> Result<RgbaImage, String> {
        let (sw, sh) = (self.width as usize, self.height as usize);
        self.convert(dw, dh, |planes| {
            let pixels = sized_pixels(&planes, sw, sh, dw as usize, dh as usize, |c| {
                [c[0], c[1], c[2], 255]
            })?;
            Ok(rgba_bytes(pixels))
        })
    }

    /// Copy the sample into owned planes so a worker thread can convert it.
    /// `IMFSample` is a COM pointer that is not `Send`, and the export encoders
    /// convert several frames at once; the copy is a couple of plain memcpys.
    pub fn to_nv12(&self) -> Result<Nv12Frame, String> {
        self.convert_planes(|planes| {
            Ok(Nv12Frame {
                luma: planes.luma.to_vec(),
                chroma: planes.chroma.to_vec(),
                pitch: planes.pitch,
                width: self.width,
                height: self.height,
            })
        })
    }

    fn convert(
        &self,
        out_w: u32,
        out_h: u32,
        convert: impl FnOnce(Planes<'_>) -> Result<Vec<u8>, String>,
    ) -> Result<RgbaImage, String> {
        let rgba = self.convert_planes(convert)?;
        RgbaImage::from_raw(out_w, out_h, rgba).ok_or_else(|| "bad rgba frame".to_string())
    }

    fn convert_planes<T>(
        &self,
        convert: impl FnOnce(Planes<'_>) -> Result<T, String>,
    ) -> Result<T, String> {
        let buffer = unsafe { self.sample.GetBufferByIndex(0) }
            .map_err(|e| media_err("GetBufferByIndex", e))?;
        let two_d: Option<IMF2DBuffer> = buffer.cast().ok();
        let mut luma: *mut u8 = ptr::null_mut();
        let mut pitch = if self.stride > 0 {
            self.stride
        } else {
            self.width as i32
        };
        let mut locked_2d = false;
        unsafe {
            if let Some(ref b) = two_d {
                if b.Lock2D(&mut luma, &mut pitch).is_ok() {
                    locked_2d = true;
                }
            }
            if !locked_2d {
                if let Err(e) = buffer.Lock(&mut luma, None, None) {
                    return Err(media_err("buffer Lock", e));
                }
            }
        }
        let planes = self.planes_at(luma, pitch);
        let out = planes.and_then(convert);
        unsafe {
            if locked_2d {
                if let Some(ref b) = two_d {
                    let _ = b.Unlock2D();
                }
            } else {
                let _ = buffer.Unlock();
            }
        }
        out
    }

    /// Borrow the locked buffer as NV12 planes. The slice length follows the
    /// NV12 layout the converter already assumes: `pitch` bytes per luma row
    /// and per chroma row, with half as many chroma rows.
    fn planes_at(&self, luma: *mut u8, pitch: i32) -> Result<Planes<'_>, String> {
        if luma.is_null() || pitch <= 0 {
            return Err("bad nv12 buffer".into());
        }
        let (h, pitch) = (self.height as usize, pitch as usize);
        let luma_len = pitch * h;
        let chroma_len = pitch * h.div_ceil(2);
        let all = unsafe { std::slice::from_raw_parts(luma as *const u8, luma_len + chroma_len) };
        Ok(Planes {
            luma: &all[..luma_len],
            chroma: &all[luma_len..],
            pitch,
        })
    }
}

/// Owned NV12 planes plus the row pitch, used when conversion has to leave the
/// Media Foundation reader thread.
pub struct Nv12Frame {
    luma: Vec<u8>,
    chroma: Vec<u8>,
    pitch: usize,
    pub width: u32,
    pub height: u32,
}

impl Nv12Frame {
    fn planes(&self) -> Planes<'_> {
        Planes {
            luma: &self.luma,
            chroma: &self.chroma,
            pitch: self.pitch,
        }
    }

    /// Box-filter to the export size and map each pixel directly, skipping the
    /// RGBA frame entirely. The GIF exporter writes palette indices this way:
    /// a 1280x720 RGBA frame is 3.7 MB, and one per in-flight frame is the
    /// biggest transient allocation in the exporter.
    pub fn map_sized<T>(
        &self,
        dw: u32,
        dh: u32,
        map: impl FnMut([u8; 3]) -> T,
    ) -> Result<Vec<T>, String> {
        let (sw, sh) = (self.width as usize, self.height as usize);
        sized_pixels(&self.planes(), sw, sh, dw as usize, dh as usize, map)
    }

    pub fn to_rgba_nearest(&self, dw: u32, dh: u32) -> Result<RgbaImage, String> {
        let (sw, sh) = (self.width as usize, self.height as usize);
        let rgba = nv12_to_rgba_nearest(&self.planes(), sw, sh, dw as usize, dh as usize)?;
        RgbaImage::from_raw(dw, dh, rgba).ok_or_else(|| "bad rgba frame".to_string())
    }
}

pub struct Planes<'a> {
    luma: &'a [u8],
    chroma: &'a [u8],
    pitch: usize,
}

pub struct VideoReader {
    reader: IMFSourceReader,
    stream: u32,
    w: u32,
    h: u32,
    stride: i32,
}

fn media_err(what: &str, e: windows::core::Error) -> String {
    format!("{what}: {e}")
}

fn wide(path: &Path) -> Vec<u16> {
    use std::os::windows::ffi::OsStrExt;
    path.as_os_str().encode_wide().chain(Some(0)).collect()
}

fn frame_size(t: &IMFMediaType) -> Option<(u32, u32)> {
    let packed = unsafe { t.GetUINT64(&MF_MT_FRAME_SIZE) }.ok()?;
    Some(((packed >> 32) as u32, packed as u32))
}

fn default_stride(t: &IMFMediaType) -> Option<i32> {
    unsafe { t.GetUINT32(&MF_MT_DEFAULT_STRIDE) }
        .ok()
        .map(|v| v as i32)
}

fn pack2(a: u32, b: u32) -> u64 {
    ((a as u64) << 32) | b as u64
}

impl VideoReader {
    pub fn open(path: &Path) -> Result<Self, String> {
        let url = wide(path);
        unsafe {
            let reader = MFCreateSourceReaderFromURL(PCWSTR(url.as_ptr()), None::<&IMFAttributes>)
                .map_err(|e| media_err("MFCreateSourceReaderFromURL", e))?;
            let stream = MF_SOURCE_READER_FIRST_VIDEO_STREAM.0 as u32;
            reader
                .SetStreamSelection(MF_SOURCE_READER_ALL_STREAMS.0 as u32, false)
                .map_err(|e| media_err("deselect streams", e))?;
            reader
                .SetStreamSelection(stream, true)
                .map_err(|e| media_err("select video stream", e))?;

            let native = reader
                .GetNativeMediaType(stream, 0)
                .map_err(|e| media_err("GetNativeMediaType", e))?;
            let (w, h) =
                frame_size(&native).ok_or_else(|| "source has no frame size".to_string())?;

            let out = MFCreateMediaType().map_err(|e| media_err("MFCreateMediaType", e))?;
            out.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video)
                .map_err(|e| media_err("output major type", e))?;
            out.SetGUID(&MF_MT_SUBTYPE, &MFVideoFormat_NV12)
                .map_err(|e| media_err("output subtype", e))?;
            out.SetUINT32(&MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive.0 as u32)
                .map_err(|e| media_err("output interlace", e))?;
            out.SetUINT64(&MF_MT_FRAME_SIZE, pack2(w, h))
                .map_err(|e| media_err("output frame size", e))?;
            reader
                .SetCurrentMediaType(stream, None, &out)
                .map_err(|e| media_err("SetCurrentMediaType", e))?;

            let actual = reader
                .GetCurrentMediaType(stream)
                .map_err(|e| media_err("GetCurrentMediaType", e))?;
            let (w, h) =
                frame_size(&actual).ok_or_else(|| "decoded stream has no size".to_string())?;
            let stride = default_stride(&actual).unwrap_or((w * 4) as i32);
            Ok(Self {
                reader,
                stream,
                w,
                h,
                stride,
            })
        }
    }

    pub fn size(&self) -> (u32, u32) {
        (self.w, self.h)
    }

    /// Reads the next sample without the NV12 -> RGBA conversion. Callers that
    /// only need every Nth frame (the GIF/WebP exporters) can skip the
    /// expensive conversion for the rest.
    pub fn next_raw(&mut self) -> Result<Option<RawFrame>, String> {
        loop {
            let mut flags = 0u32;
            let mut sample: Option<IMFSample> = None;
            let mut ts = 0i64;
            unsafe {
                self.reader
                    .ReadSample(
                        self.stream,
                        0,
                        None,
                        Some(&mut flags),
                        Some(&mut ts),
                        Some(&mut sample),
                    )
                    .map_err(|e| media_err("ReadSample", e))?;
            }
            if flags & MF_SOURCE_READERF_ENDOFSTREAM.0 as u32 != 0 {
                return Ok(None);
            }
            if flags & MF_SOURCE_READERF_CURRENTMEDIATYPECHANGED.0 as u32 != 0 {
                let actual = unsafe { self.reader.GetCurrentMediaType(self.stream) }
                    .map_err(|e| media_err("GetCurrentMediaType", e))?;
                if let Some((w, h)) = frame_size(&actual) {
                    self.w = w;
                    self.h = h;
                }
                self.stride = default_stride(&actual).unwrap_or((self.w * 4) as i32);
            }
            let Some(sample) = sample else { continue };
            let mut dur = unsafe { sample.GetSampleDuration().unwrap_or(0) };
            if dur <= 0 {
                // Some encoders omit sample durations; 100 ms is only used as
                // a fallback for the exported frame delay.
                dur = 1_000_000;
            }
            return Ok(Some(RawFrame {
                sample,
                width: self.w,
                height: self.h,
                stride: self.stride,
                time: ts,
                duration: dur,
            }));
        }
    }

    pub fn next(&mut self) -> Result<Option<DecodedFrame>, String> {
        let Some(raw) = self.next_raw()? else {
            return Ok(None);
        };
        Ok(Some(DecodedFrame {
            image: raw.to_rgba()?,
            time: raw.time,
            duration: raw.duration,
        }))
    }

    /// Seek back to the first sample so the GIF palette pass and the encode
    /// pass can share one Media Foundation reader instead of paying the
    /// ~0.15 s source-reader setup twice.
    pub fn rewind(&mut self) -> Result<(), String> {
        use windows::Win32::System::Com::StructuredStorage::PROPVARIANT;
        use windows::Win32::System::Variant::VT_I8;

        let mut position = PROPVARIANT::default();
        unsafe {
            (*position.Anonymous.Anonymous).vt = VT_I8;
            (*position.Anonymous.Anonymous).Anonymous.hVal = 0;
        }
        unsafe {
            self.reader
                .SetCurrentPosition(&windows::core::GUID::zeroed(), &position)
        }
        .map_err(|e| media_err("SetCurrentPosition", e))?;
        unsafe { self.reader.Flush(self.stream) }.map_err(|e| media_err("Flush", e))?;
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::hint::black_box;
    use std::time::Instant;

    #[test]
    #[ignore = "benchmark: NV12 conversion for 24 1080p frames"]
    fn bench_nv12_conversion() {
        let (w, h) = (1920usize, 1080usize);
        let buf = vec![0x80u8; w * h * 3 / 2];
        let planes = Planes {
            luma: &buf[..w * h],
            chroma: &buf[w * h..],
            pitch: w,
        };
        let started = Instant::now();
        for _ in 0..24 {
            let rgba = nv12_to_rgba(&planes, w, h).expect("rgba");
            black_box(rgba);
        }
        println!(">>> nv12 24x1080p: {:.3}s", started.elapsed().as_secs_f64());

        let started = Instant::now();
        for _ in 0..24 {
            let pixels =
                sized_pixels(&planes, w, h, 1280, 720, |c| [c[0], c[1], c[2], 255]).expect("rgba");
            let rgba = rgba_bytes(pixels);
            black_box(rgba);
        }
        println!(
            ">>> nv12 24x1080p -> 1280x720: {:.3}s",
            started.elapsed().as_secs_f64()
        );
    }
}

/// BT.709 limited-range NV12 -> RGBA. Both planes share the same row pitch.
fn nv12_to_rgba(planes: &Planes<'_>, w: usize, h: usize) -> Result<Vec<u8>, String> {
    let (uw, uh, pitch) = (w, h, planes.pitch);
    if uw == 0 || uh == 0 {
        return Err("bad nv12 buffer".into());
    }
    let mut out = vec![0u8; uw * uh * 4];
    for y in 0..uh {
        let y_row = &planes.luma[y * pitch..y * pitch + uw];
        let uv_row = &planes.chroma[(y / 2) * pitch..(y / 2) * pitch + uw];
        let dst = &mut out[y * uw * 4..(y + 1) * uw * 4];
        // Two luma pixels share one U/V pair. Doing both at once removes the
        // per-pixel `x / 2` division and halves the chroma loads; this loop is
        // the hot path for GIF/WebP/retime exports.
        let mut x = 0usize;
        while x + 1 < uw {
            let u = uv_row[x] as i32 - 128;
            let v = uv_row[x + 1] as i32 - 128;
            let ru = 459 * v;
            let gu = -55 * u - 136 * v;
            let bu = 541 * u;
            let base0 = 298 * (y_row[x] as i32 - 16);
            let base1 = 298 * (y_row[x + 1] as i32 - 16);
            let o = x * 4;
            dst[o] = ((base0 + ru) >> 8).clamp(0, 255) as u8;
            dst[o + 1] = ((base0 + gu) >> 8).clamp(0, 255) as u8;
            dst[o + 2] = ((base0 + bu) >> 8).clamp(0, 255) as u8;
            dst[o + 3] = 255;
            dst[o + 4] = ((base1 + ru) >> 8).clamp(0, 255) as u8;
            dst[o + 5] = ((base1 + gu) >> 8).clamp(0, 255) as u8;
            dst[o + 6] = ((base1 + bu) >> 8).clamp(0, 255) as u8;
            dst[o + 7] = 255;
            x += 2;
        }
        if x < uw {
            let pair = uw.saturating_sub(2);
            let u = uv_row[pair] as i32 - 128;
            let v = uv_row[pair + 1] as i32 - 128;
            let base = 298 * (y_row[x] as i32 - 16);
            let o = x * 4;
            dst[o] = ((base + 459 * v) >> 8).clamp(0, 255) as u8;
            dst[o + 1] = ((base - 55 * u - 136 * v) >> 8).clamp(0, 255) as u8;
            dst[o + 2] = ((base + 541 * u) >> 8).clamp(0, 255) as u8;
            dst[o + 3] = 255;
        }
    }
    Ok(out)
}

/// BT.709 limited-range NV12 box filter to a different size. Each destination
/// pixel is handed to `map` as RGB, so callers can write RGBA, palette indices
/// or anything else without materializing a full-size RGBA frame.
fn sized_pixels<T>(
    planes: &Planes<'_>,
    sw: usize,
    sh: usize,
    dw: usize,
    dh: usize,
    mut map: impl FnMut([u8; 3]) -> T,
) -> Result<Vec<T>, String> {
    if sw == 0 || sh == 0 || dw == 0 || dh == 0 {
        return Err("bad nv12 buffer".into());
    }
    let pitch = planes.pitch;
    let uv_len = sw + (sw & 1);

    // The source span for each destination pixel. Ceil keeps every source
    // pixel represented when downscaling by a fractional factor.
    let x_spans: Vec<(usize, usize)> = (0..dw)
        .map(|x| {
            let x0 = x * sw / dw;
            let x1 = (((x + 1) * sw + dw - 1) / dw).min(sw).max(x0 + 1);
            (x0, x1)
        })
        .collect();
    let y_spans: Vec<(usize, usize)> = (0..dh)
        .map(|y| {
            let y0 = y * sh / dh;
            let y1 = (((y + 1) * sh + dh - 1) / dh).min(sh).max(y0 + 1);
            (y0, y1)
        })
        .collect();

    let mut out = Vec::with_capacity(dw * dh);
    for &(y0, y1) in &y_spans {
        let rows = (y1 - y0) as u32;
        for &(x0, x1) in &x_spans {
            let cols = (x1 - x0) as u32;
            let mut y_sum = 0u32;
            let mut u_sum = 0u32;
            let mut v_sum = 0u32;
            for sy in y0..y1 {
                let y_row = &planes.luma[sy * pitch..sy * pitch + sw];
                let uv_row = &planes.chroma[(sy / 2) * pitch..(sy / 2) * pitch + uv_len];
                for sx in x0..x1 {
                    y_sum += y_row[sx] as u32;
                    let pair = sx & !1;
                    u_sum += uv_row[pair] as u32;
                    v_sum += uv_row[pair + 1] as u32;
                }
            }
            let n = (rows * cols).max(1);
            let c = (y_sum / n) as i32 - 16;
            let u = (u_sum / n) as i32 - 128;
            let v = (v_sum / n) as i32 - 128;
            let base = 298 * c;
            out.push(map([
                ((base + 459 * v) >> 8).clamp(0, 255) as u8,
                ((base - 55 * u - 136 * v) >> 8).clamp(0, 255) as u8,
                ((base + 541 * u) >> 8).clamp(0, 255) as u8,
            ]));
        }
    }
    Ok(out)
}

fn rgba_bytes(pixels: Vec<[u8; 4]>) -> Vec<u8> {
    let mut out = Vec::with_capacity(pixels.len() * 4);
    for px in pixels {
        out.extend_from_slice(&px);
    }
    out
}

fn nv12_to_rgba_nearest(
    planes: &Planes<'_>,
    sw: usize,
    sh: usize,
    dw: usize,
    dh: usize,
) -> Result<Vec<u8>, String> {
    if sw == 0 || sh == 0 || dw == 0 || dh == 0 {
        return Err("bad nv12 buffer".into());
    }
    let pitch = planes.pitch;
    let uv_len = sw + (sw & 1);
    let xmap: Vec<usize> = (0..dw).map(|x| x * sw / dw).collect();
    let mut out = vec![0u8; dw * dh * 4];
    for (dy, dst) in out.chunks_exact_mut(dw * 4).enumerate() {
        let sy = dy * sh / dh;
        let y_row = &planes.luma[sy * pitch..sy * pitch + sw];
        let uv_row = &planes.chroma[(sy / 2) * pitch..(sy / 2) * pitch + uv_len];
        for (dx, &sx) in xmap.iter().enumerate() {
            let pair = sx & !1;
            let c = y_row[sx] as i32 - 16;
            let u = uv_row[pair] as i32 - 128;
            let v = uv_row[pair + 1] as i32 - 128;
            let base = 298 * c;
            let o = dx * 4;
            dst[o] = ((base + 459 * v) >> 8).clamp(0, 255) as u8;
            dst[o + 1] = ((base - 55 * u - 136 * v) >> 8).clamp(0, 255) as u8;
            dst[o + 2] = ((base + 541 * u) >> 8).clamp(0, 255) as u8;
            dst[o + 3] = 255;
        }
    }
    Ok(out)
}

/// PCM16 48 kHz stereo reader used to preserve the audio track when an MP4 is
/// re-encoded at a non-default speed.
pub struct AudioReader {
    reader: IMFSourceReader,
    stream: u32,
    done: bool,
}

impl AudioReader {
    pub fn open(path: &Path) -> Result<Self, String> {
        let url = wide(path);
        unsafe {
            let reader = MFCreateSourceReaderFromURL(PCWSTR(url.as_ptr()), None::<&IMFAttributes>)
                .map_err(|e| media_err("MFCreateSourceReaderFromURL(audio)", e))?;
            let stream = MF_SOURCE_READER_FIRST_AUDIO_STREAM.0 as u32;
            reader
                .SetStreamSelection(MF_SOURCE_READER_ALL_STREAMS.0 as u32, false)
                .map_err(|e| media_err("deselect streams", e))?;
            reader
                .SetStreamSelection(stream, true)
                .map_err(|e| media_err("select audio stream", e))?;
            let out = MFCreateMediaType().map_err(|e| media_err("MFCreateMediaType", e))?;
            out.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Audio)
                .map_err(|e| media_err("audio major type", e))?;
            out.SetGUID(&MF_MT_SUBTYPE, &MFAudioFormat_PCM)
                .map_err(|e| media_err("audio subtype", e))?;
            out.SetUINT32(&MF_MT_AUDIO_SAMPLES_PER_SECOND, 48_000)
                .map_err(|e| media_err("audio rate", e))?;
            out.SetUINT32(&MF_MT_AUDIO_NUM_CHANNELS, 2)
                .map_err(|e| media_err("audio channels", e))?;
            out.SetUINT32(&MF_MT_AUDIO_BITS_PER_SAMPLE, 16)
                .map_err(|e| media_err("audio bits", e))?;
            out.SetUINT32(&MF_MT_AUDIO_BLOCK_ALIGNMENT, 4)
                .map_err(|e| media_err("audio align", e))?;
            out.SetUINT32(&MF_MT_AUDIO_AVG_BYTES_PER_SECOND, 192_000)
                .map_err(|e| media_err("audio rate bytes", e))?;
            reader
                .SetCurrentMediaType(stream, None, &out)
                .map_err(|e| media_err("SetCurrentMediaType(audio)", e))?;
            Ok(Self {
                reader,
                stream,
                done: false,
            })
        }
    }

    /// Returns `(pcm16 interleaved, time, duration)` in 100 ns ticks.
    pub fn next(&mut self) -> Result<Option<(Vec<i16>, i64, i64)>, String> {
        if self.done {
            return Ok(None);
        }
        loop {
            let mut flags = 0u32;
            let mut sample: Option<windows::Win32::Media::MediaFoundation::IMFSample> = None;
            let mut ts = 0i64;
            unsafe {
                self.reader
                    .ReadSample(
                        self.stream,
                        0,
                        None,
                        Some(&mut flags),
                        Some(&mut ts),
                        Some(&mut sample),
                    )
                    .map_err(|e| media_err("ReadSample(audio)", e))?;
            }
            if flags & MF_SOURCE_READERF_ENDOFSTREAM.0 as u32 != 0 {
                self.done = true;
                return Ok(None);
            }
            let Some(sample) = sample else { continue };
            let dur = unsafe { sample.GetSampleDuration().unwrap_or(0) }.max(1);
            let buffer = unsafe { sample.ConvertToContiguousBuffer() }
                .map_err(|e| media_err("ConvertToContiguousBuffer(audio)", e))?;
            let mut data: *mut u8 = ptr::null_mut();
            let mut len = 0u32;
            unsafe {
                buffer
                    .Lock(&mut data, None, Some(&mut len))
                    .map_err(|e| media_err("audio buffer Lock", e))?;
            }
            let mut pcm = vec![0i16; len as usize / 2];
            if !data.is_null() && len >= 2 {
                unsafe {
                    ptr::copy_nonoverlapping(data as *const i16, pcm.as_mut_ptr(), pcm.len());
                    let _ = buffer.Unlock();
                }
            } else {
                unsafe {
                    let _ = buffer.Unlock();
                }
            }
            if pcm.is_empty() {
                continue;
            }
            return Ok(Some((pcm, ts, dur)));
        }
    }
}
