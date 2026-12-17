//! Media Foundation H.264 encoder behind an IMFSinkWriter.
//!
//! We convert each captured BGRA frame to NV12 ourselves (BT.709 limited
//! range) and hand it to the H.264 encoder shipped with Windows, so recording
//! needs no external ffmpeg build and no GPL code. MF's own RGB->NV12 path
//! proved unreliable: it returned zero chroma (bright green video) on this
//! machine.

use std::path::Path;
use std::ptr;
use std::sync::OnceLock;

use windows::core::PCWSTR;
use windows::Win32::Media::MediaFoundation::{
    IMFAttributes, IMFSinkWriter, MFAudioFormat_AAC, MFAudioFormat_PCM, MFCreateMediaType,
    MFCreateMemoryBuffer, MFCreateSample, MFCreateSinkWriterFromURL, MFMediaType_Audio,
    MFMediaType_Video, MFShutdown, MFStartup, MFVideoFormat_H264, MFVideoFormat_NV12,
    MFVideoInterlace_Progressive, MF_MT_AAC_AUDIO_PROFILE_LEVEL_INDICATION, MF_MT_AAC_PAYLOAD_TYPE,
    MF_MT_AUDIO_AVG_BYTES_PER_SECOND, MF_MT_AUDIO_BITS_PER_SAMPLE, MF_MT_AUDIO_BLOCK_ALIGNMENT,
    MF_MT_AUDIO_NUM_CHANNELS, MF_MT_AUDIO_SAMPLES_PER_SECOND, MF_MT_AVG_BITRATE,
    MF_MT_DEFAULT_STRIDE, MF_MT_FRAME_RATE, MF_MT_FRAME_SIZE, MF_MT_INTERLACE_MODE,
    MF_MT_MAJOR_TYPE, MF_MT_MAX_KEYFRAME_SPACING, MF_MT_PIXEL_ASPECT_RATIO, MF_MT_SUBTYPE,
    MF_VERSION,
};
use windows::Win32::System::Com::{CoInitializeEx, COINIT_MULTITHREADED};

/// Clock ticks (100 ns) per second, the timebase MF samples use.
pub const TICKS_PER_SECOND: i64 = 10_000_000;

fn media_err(what: &str, e: windows::core::Error) -> String {
    format!("{what}: {e}")
}

/// Per-thread COM + MF setup. Call once at the top of the recording thread.
pub fn init() -> Result<(), String> {
    unsafe {
        let hr = CoInitializeEx(None, COINIT_MULTITHREADED);
        // RPC_E_CHANGED_MODE only means this thread already lives in an STA;
        // MF works either way.
        if hr.is_err() && hr.0 != 0x8001_0106u32 as i32 {
            return Err(format!("CoInitializeEx failed: {hr:?}"));
        }
        MFStartup(MF_VERSION, 0).map_err(|e| media_err("MFStartup", e))?;
    }
    Ok(())
}

pub fn shutdown() {
    unsafe {
        let _ = MFShutdown();
    }
}

fn wide(path: &Path) -> Vec<u16> {
    use std::os::windows::ffi::OsStrExt;
    path.as_os_str().encode_wide().chain(Some(0)).collect()
}

/// Pack two u32s into the UINT64 layout MFSetAttributeSize uses
/// (high dword = first value).
fn pack2(a: u32, b: u32) -> u64 {
    ((a as u64) << 32) | b as u64
}

fn bitrate_for(w: u32, h: u32, fps: u32) -> u32 {
    // ~9 Mbps at 1080p60. Extra frames add mostly near-duplicate images, so
    // the budget grows with the square root of the frame rate instead of
    // linearly (30 -> 6.6, 60 -> 9.3, 90 -> 11.4, 120 -> 13.2 Mbps): a 90 fps
    // recording does not cost half again as much disk as a 60 fps one.
    let rate = (fps.max(1) as f64 / 60.0).sqrt();
    let raw = (w as f64) * (h as f64) * 4.5 * rate;
    raw.clamp(3_000_000.0, 20_000_000.0) as u32
}

/// BT.709 limited-range tables. The H.264 encoder takes NV12, the decoder
/// assumes BT.709 for HD, so converting here keeps colours stable and avoids
/// MF's RGB path entirely.
struct Tables {
    y_r: [i32; 256],
    y_g: [i32; 256],
    y_b: [i32; 256],
    u_r: [i32; 256],
    u_g: [i32; 256],
    u_b: [i32; 256],
    v_r: [i32; 256],
    v_g: [i32; 256],
    v_b: [i32; 256],
}

static TABLES: OnceLock<Tables> = OnceLock::new();

fn tables() -> &'static Tables {
    TABLES.get_or_init(|| {
        let mut t = Tables {
            y_r: [0; 256],
            y_g: [0; 256],
            y_b: [0; 256],
            u_r: [0; 256],
            u_g: [0; 256],
            u_b: [0; 256],
            v_r: [0; 256],
            v_g: [0; 256],
            v_b: [0; 256],
        };
        for i in 0..256 {
            let v = i as i32;
            t.y_r[i] = 47 * v;
            t.y_g[i] = 157 * v;
            t.y_b[i] = 16 * 256 + 16 * v + 128;
            t.u_r[i] = -26 * v;
            t.u_g[i] = -86 * v;
            t.u_b[i] = 112 * v + 128 * 256 + 128;
            t.v_r[i] = 112 * v + 128;
            t.v_g[i] = -102 * v;
            t.v_b[i] = -10 * v + 128 * 256;
        }
        t
    })
}

#[inline]
fn clamp_u8(v: i32) -> u8 {
    v.clamp(0, 255) as u8
}

/// Convert one top-down BGRA frame into NV12 (Y plane, then interleaved UV).
fn bgra_to_nv12(pix: &[u8], w: usize, h: usize, out: &mut [u8]) {
    let t = tables();
    let (y_plane, uv_plane) = out.split_at_mut(w * h);
    for y in 0..h {
        let src = &pix[y * w * 4..(y + 1) * w * 4];
        let dst = &mut y_plane[y * w..(y + 1) * w];
        for x in 0..w {
            let s = x * 4;
            let b = src[s] as usize;
            let g = src[s + 1] as usize;
            let r = src[s + 2] as usize;
            dst[x] = clamp_u8((t.y_r[r] + t.y_g[g] + t.y_b[b]) >> 8);
        }
    }
    for by in (0..h).step_by(2) {
        for bx in (0..w).step_by(2) {
            let mut su = 0i32;
            let mut sv = 0i32;
            for dy in 0..2 {
                let row = (by + dy) * w;
                for dx in 0..2 {
                    let s = (row + bx + dx) * 4;
                    let b = pix[s] as usize;
                    let g = pix[s + 1] as usize;
                    let r = pix[s + 2] as usize;
                    su += t.u_r[r] + t.u_g[g] + t.u_b[b];
                    sv += t.v_r[r] + t.v_g[g] + t.v_b[b];
                }
            }
            let o = (by / 2) * w + bx;
            uv_plane[o] = clamp_u8(su >> 10);
            uv_plane[o + 1] = clamp_u8(sv >> 10);
        }
    }
}

pub struct Encoder {
    writer: IMFSinkWriter,
    stream: u32,
    audio_stream: Option<u32>,
    w: u32,
    h: u32,
    nv12: Vec<u8>,
}

impl Encoder {
    pub fn new(path: &Path, w: u32, h: u32, fps: u32) -> Result<Self, String> {
        Self::new_inner(path, w, h, fps, false)
    }

    pub fn new_with_audio(path: &Path, w: u32, h: u32, fps: u32) -> Result<Self, String> {
        Self::new_inner(path, w, h, fps, true)
    }

    fn new_inner(path: &Path, w: u32, h: u32, fps: u32, audio: bool) -> Result<Self, String> {
        if w == 0 || h == 0 {
            return Err("empty encoding size".into());
        }
        let url = wide(path);
        let writer = unsafe {
            MFCreateSinkWriterFromURL(
                PCWSTR(url.as_ptr()),
                None::<&windows::Win32::Media::MediaFoundation::IMFByteStream>,
                None::<&IMFAttributes>,
            )
            .map_err(|e| media_err("MFCreateSinkWriterFromURL", e))?
        };

        let out_type =
            unsafe { MFCreateMediaType() }.map_err(|e| media_err("MFCreateMediaType", e))?;
        unsafe {
            out_type
                .SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video)
                .map_err(|e| media_err("output major type", e))?;
            out_type
                .SetGUID(&MF_MT_SUBTYPE, &MFVideoFormat_H264)
                .map_err(|e| media_err("output subtype", e))?;
            out_type
                .SetUINT32(&MF_MT_AVG_BITRATE, bitrate_for(w, h, fps))
                .map_err(|e| media_err("bitrate", e))?;
            out_type
                .SetUINT32(&MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive.0 as u32)
                .map_err(|e| media_err("interlace", e))?;
            out_type
                .SetUINT64(&MF_MT_FRAME_SIZE, pack2(w, h))
                .map_err(|e| media_err("frame size", e))?;
            out_type
                .SetUINT64(&MF_MT_FRAME_RATE, pack2(fps, 1))
                .map_err(|e| media_err("frame rate", e))?;
            out_type
                .SetUINT64(&MF_MT_PIXEL_ASPECT_RATIO, pack2(1, 1))
                .map_err(|e| media_err("pixel aspect", e))?;
            // A keyframe every two seconds keeps seeking usable without
            // inflating the file.
            out_type
                .SetUINT32(&MF_MT_MAX_KEYFRAME_SPACING, fps.saturating_mul(2).max(1))
                .map_err(|e| media_err("keyframe spacing", e))?;
        }

        let stream =
            unsafe { writer.AddStream(&out_type) }.map_err(|e| media_err("AddStream", e))?;

        let audio_stream = if audio {
            Some(add_audio_stream(&writer)?)
        } else {
            None
        };

        let in_type =
            unsafe { MFCreateMediaType() }.map_err(|e| media_err("MFCreateMediaType", e))?;
        unsafe {
            in_type
                .SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video)
                .map_err(|e| media_err("input major type", e))?;
            in_type
                .SetGUID(&MF_MT_SUBTYPE, &MFVideoFormat_NV12)
                .map_err(|e| media_err("input subtype", e))?;
            in_type
                .SetUINT32(&MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive.0 as u32)
                .map_err(|e| media_err("input interlace", e))?;
            in_type
                .SetUINT64(&MF_MT_FRAME_SIZE, pack2(w, h))
                .map_err(|e| media_err("input frame size", e))?;
            in_type
                .SetUINT64(&MF_MT_FRAME_RATE, pack2(fps, 1))
                .map_err(|e| media_err("input frame rate", e))?;
            in_type
                .SetUINT32(&MF_MT_DEFAULT_STRIDE, w)
                .map_err(|e| media_err("input stride", e))?;
            writer
                .SetInputMediaType(stream, &in_type, None::<&IMFAttributes>)
                .map_err(|e| media_err("SetInputMediaType", e))?;
            writer
                .BeginWriting()
                .map_err(|e| media_err("BeginWriting", e))?;
        }

        Ok(Self {
            writer,
            stream,
            audio_stream,
            w,
            h,
            nv12: vec![0u8; (w * h * 3 / 2) as usize],
        })
    }

    /// Write one top-down BGRA frame. `pts` and `duration` are in 100 ns ticks.
    pub fn write(&mut self, pix: &[u8], pts: i64, duration: i64) -> Result<(), String> {
        let (w, h) = (self.w as usize, self.h as usize);
        if pix.len() < w * h * 4 {
            return Err(format!("frame has {} bytes, need {}", pix.len(), w * h * 4));
        }
        let len = self.nv12.len() as u32;
        bgra_to_nv12(pix, w, h, &mut self.nv12);
        unsafe {
            let buffer =
                MFCreateMemoryBuffer(len).map_err(|e| media_err("MFCreateMemoryBuffer", e))?;
            let mut dst: *mut u8 = ptr::null_mut();
            buffer
                .Lock(&mut dst, None, None)
                .map_err(|e| media_err("buffer Lock", e))?;
            ptr::copy_nonoverlapping(self.nv12.as_ptr(), dst, len as usize);
            let _ = buffer.Unlock();
            buffer
                .SetCurrentLength(len)
                .map_err(|e| media_err("SetCurrentLength", e))?;

            let sample = MFCreateSample().map_err(|e| media_err("MFCreateSample", e))?;
            sample
                .AddBuffer(&buffer)
                .map_err(|e| media_err("AddBuffer", e))?;
            sample
                .SetSampleTime(pts)
                .map_err(|e| media_err("SetSampleTime", e))?;
            sample
                .SetSampleDuration(duration)
                .map_err(|e| media_err("SetSampleDuration", e))?;
            self.writer
                .WriteSample(self.stream, &sample)
                .map_err(|e| media_err("WriteSample", e))?;
        }
        Ok(())
    }

    /// Write interleaved 48 kHz stereo PCM16. `pts`/`duration` are in the same
    /// 100 ns timebase as the video samples.
    pub fn write_audio(&mut self, pcm: &[i16], pts: i64, duration: i64) -> Result<(), String> {
        let Some(stream) = self.audio_stream else {
            return Ok(());
        };
        if pcm.is_empty() {
            return Ok(());
        }
        let bytes = unsafe { std::slice::from_raw_parts(pcm.as_ptr() as *const u8, pcm.len() * 2) };
        unsafe {
            let buffer = MFCreateMemoryBuffer(bytes.len() as u32)
                .map_err(|e| media_err("MFCreateMemoryBuffer(audio)", e))?;
            let mut dst: *mut u8 = ptr::null_mut();
            buffer
                .Lock(&mut dst, None, None)
                .map_err(|e| media_err("audio buffer Lock", e))?;
            ptr::copy_nonoverlapping(bytes.as_ptr(), dst, bytes.len());
            let _ = buffer.Unlock();
            buffer
                .SetCurrentLength(bytes.len() as u32)
                .map_err(|e| media_err("audio SetCurrentLength", e))?;
            let sample = MFCreateSample().map_err(|e| media_err("MFCreateSample(audio)", e))?;
            sample
                .AddBuffer(&buffer)
                .map_err(|e| media_err("audio AddBuffer", e))?;
            sample
                .SetSampleTime(pts)
                .map_err(|e| media_err("audio SetSampleTime", e))?;
            sample
                .SetSampleDuration(duration)
                .map_err(|e| media_err("audio SetSampleDuration", e))?;
            self.writer
                .WriteSample(stream, &sample)
                .map_err(|e| media_err("audio WriteSample", e))?;
        }
        Ok(())
    }

    /// Flush and close the MP4. Dropping the writer instead of calling this
    /// leaves a truncated file, so cancel paths must not use it.
    pub fn finish(self) -> Result<(), String> {
        unsafe { self.writer.Finalize().map_err(|e| media_err("Finalize", e)) }
    }
}

fn add_audio_stream(writer: &IMFSinkWriter) -> Result<u32, String> {
    let out_type = unsafe { MFCreateMediaType() }.map_err(|e| media_err("MFCreateMediaType", e))?;
    unsafe {
        out_type
            .SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Audio)
            .map_err(|e| media_err("audio major type", e))?;
        out_type
            .SetGUID(&MF_MT_SUBTYPE, &MFAudioFormat_AAC)
            .map_err(|e| media_err("audio subtype", e))?;
        out_type
            .SetUINT32(&MF_MT_AUDIO_BITS_PER_SAMPLE, 16)
            .map_err(|e| media_err("audio bits", e))?;
        out_type
            .SetUINT32(&MF_MT_AUDIO_SAMPLES_PER_SECOND, 48_000)
            .map_err(|e| media_err("audio rate", e))?;
        out_type
            .SetUINT32(&MF_MT_AUDIO_NUM_CHANNELS, 2)
            .map_err(|e| media_err("audio channels", e))?;
        // 128 kbps AAC-LC.
        out_type
            .SetUINT32(&MF_MT_AUDIO_AVG_BYTES_PER_SECOND, 16_000)
            .map_err(|e| media_err("audio bitrate", e))?;
        out_type
            .SetUINT32(&MF_MT_AAC_PAYLOAD_TYPE, 0)
            .map_err(|e| media_err("aac payload", e))?;
        out_type
            .SetUINT32(&MF_MT_AAC_AUDIO_PROFILE_LEVEL_INDICATION, 0x29)
            .map_err(|e| media_err("aac profile", e))?;
    }
    let stream =
        unsafe { writer.AddStream(&out_type) }.map_err(|e| media_err("AddStream(audio)", e))?;

    let in_type = unsafe { MFCreateMediaType() }.map_err(|e| media_err("MFCreateMediaType", e))?;
    unsafe {
        in_type
            .SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Audio)
            .map_err(|e| media_err("audio input major", e))?;
        in_type
            .SetGUID(&MF_MT_SUBTYPE, &MFAudioFormat_PCM)
            .map_err(|e| media_err("audio input subtype", e))?;
        in_type
            .SetUINT32(&MF_MT_AUDIO_BITS_PER_SAMPLE, 16)
            .map_err(|e| media_err("audio input bits", e))?;
        in_type
            .SetUINT32(&MF_MT_AUDIO_SAMPLES_PER_SECOND, 48_000)
            .map_err(|e| media_err("audio input rate", e))?;
        in_type
            .SetUINT32(&MF_MT_AUDIO_NUM_CHANNELS, 2)
            .map_err(|e| media_err("audio input channels", e))?;
        in_type
            .SetUINT32(&MF_MT_AUDIO_BLOCK_ALIGNMENT, 4)
            .map_err(|e| media_err("audio input align", e))?;
        in_type
            .SetUINT32(&MF_MT_AUDIO_AVG_BYTES_PER_SECOND, 192_000)
            .map_err(|e| media_err("audio input rate bytes", e))?;
        writer
            .SetInputMediaType(stream, &in_type, None::<&IMFAttributes>)
            .map_err(|e| media_err("audio SetInputMediaType", e))?;
    }
    Ok(stream)
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::{SystemTime, UNIX_EPOCH};

    fn temp_path(ext: &str) -> std::path::PathBuf {
        let n = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        std::env::temp_dir().join(format!("winpaste-mf-{n}.{ext}"))
    }

    #[test]
    fn bitrate_grows_slower_than_the_frame_rate() {
        let (f30, f60, f90, f120) = (
            bitrate_for(1920, 1080, 30),
            bitrate_for(1920, 1080, 60),
            bitrate_for(1920, 1080, 90),
            bitrate_for(1920, 1080, 120),
        );
        assert!((9_000_000..=9_700_000).contains(&f60), "1080p60 = {f60}");
        assert!(f30 < f60 && f60 < f90 && f90 < f120);
        assert!(f90 < f60 * 3 / 2, "1080p90 = {f90}, 1080p60 = {f60}");
        assert_eq!(bitrate_for(16, 16, 60), 3_000_000);
    }

    #[test]
    fn encodes_an_h264_mp4() {
        init().expect("mf init");
        let path = temp_path("mp4");
        let mut enc = Encoder::new(&path, 64, 48, 30).expect("encoder");
        for i in 0..24 {
            let mut pix = vec![0u8; 64 * 48 * 4];
            for y in 0..48 {
                for x in 0..64 {
                    let off = (y * 64 + x) * 4;
                    pix[off] = (x * 4 + i) as u8;
                    pix[off + 1] = (y * 5) as u8;
                    pix[off + 2] = (i * 10) as u8;
                    pix[off + 3] = 255;
                }
            }
            enc.write(
                &pix,
                i as i64 * TICKS_PER_SECOND / 30,
                TICKS_PER_SECOND / 30,
            )
            .expect("write");
        }
        enc.finish().expect("finalize");
        let size = std::fs::metadata(&path).map(|m| m.len()).unwrap_or(0);
        assert!(size > 1024, "mp4 is only {size} bytes");
        let head = std::fs::read(&path).unwrap_or_default();
        assert!(head.windows(4).any(|w| w == b"ftyp"), "missing ftyp box");
        let _ = std::fs::remove_file(&path);
        shutdown();
    }
}
