//! WASAPI loopback + microphone capture for MP4 recordings.
//!
//! Everything is mixed to 48 kHz stereo PCM16, which the Media Foundation AAC
//! encoder in `encode.rs` takes. GIF and WebP exports are silent by design.
//! Capture failure is never fatal: the recording continues without audio and
//! the reason is logged.

use std::ffi::c_void;

use windows::Win32::Media::Audio::{
    eCapture, eConsole, eRender, IAudioCaptureClient, IAudioClient, IMMDeviceEnumerator,
    MMDeviceEnumerator, AUDCLNT_BUFFERFLAGS_SILENT, AUDCLNT_SHAREMODE_SHARED,
    AUDCLNT_STREAMFLAGS_LOOPBACK, WAVEFORMATEXTENSIBLE,
};
use windows::Win32::Media::KernelStreaming::KSDATAFORMAT_SUBTYPE_PCM;
use windows::Win32::Media::Multimedia::{KSDATAFORMAT_SUBTYPE_IEEE_FLOAT, WAVE_FORMAT_IEEE_FLOAT};
use windows::Win32::System::Com::{CoCreateInstance, CoTaskMemFree, CLSCTX_ALL};

pub const SAMPLE_RATE: u32 = 48_000;
const CHANNELS: usize = 2;
const TICKS_PER_SECOND: i64 = 10_000_000;

struct Device {
    client: IAudioClient,
    capture: IAudioCaptureClient,
    rate: u32,
    channels: usize,
    float: bool,
    bits: u16,
    /// Interleaved stereo at the device rate.
    resampler: Resampler,
}

struct Resampler {
    pos: f64,
    step: f64,
    last: [f32; CHANNELS],
    primed: bool,
}

impl Resampler {
    fn new(src_rate: u32) -> Self {
        Self {
            pos: 0.0,
            step: src_rate as f64 / SAMPLE_RATE as f64,
            last: [0.0; CHANNELS],
            primed: false,
        }
    }

    /// Linear resample one chunk of stereo frames to 48 kHz.
    fn push(&mut self, input: &[[f32; CHANNELS]], out: &mut Vec<[f32; CHANNELS]>) {
        if input.is_empty() {
            return;
        }
        if (self.step - 1.0).abs() < f64::EPSILON {
            out.extend_from_slice(input);
            self.last = *input.last().unwrap();
            self.primed = true;
            return;
        }
        for cur in input {
            if !self.primed {
                self.last = *cur;
                self.primed = true;
            }
            while self.pos < 1.0 {
                let t = self.pos as f32;
                out.push([
                    self.last[0] + (cur[0] - self.last[0]) * t,
                    self.last[1] + (cur[1] - self.last[1]) * t,
                ]);
                self.pos += self.step;
            }
            self.pos -= 1.0;
            self.last = *cur;
        }
    }
}

impl Device {
    fn open(loopback: bool) -> Result<Self, String> {
        unsafe {
            let enumerator: IMMDeviceEnumerator =
                CoCreateInstance(&MMDeviceEnumerator, None, CLSCTX_ALL)
                    .map_err(|e| format!("MMDeviceEnumerator: {e}"))?;
            let flow = if loopback { eRender } else { eCapture };
            let device = enumerator
                .GetDefaultAudioEndpoint(flow, eConsole)
                .map_err(|e| format!("GetDefaultAudioEndpoint: {e}"))?;
            let client: IAudioClient = device
                .Activate(CLSCTX_ALL, None)
                .map_err(|e| format!("IAudioClient Activate: {e}"))?;
            let fmt = client
                .GetMixFormat()
                .map_err(|e| format!("GetMixFormat: {e}"))?;
            let rate = (*fmt).nSamplesPerSec;
            let channels = (*fmt).nChannels as usize;
            let bits = (*fmt).wBitsPerSample;
            let mut float = (*fmt).wFormatTag as u32 == WAVE_FORMAT_IEEE_FLOAT;
            if (*fmt).wFormatTag as u32 == 0xFFFE {
                let ext = &*(fmt as *const WAVEFORMATEXTENSIBLE);
                let sub = std::ptr::addr_of!(ext.SubFormat).read_unaligned();
                float = sub == KSDATAFORMAT_SUBTYPE_IEEE_FLOAT;
                if sub != KSDATAFORMAT_SUBTYPE_IEEE_FLOAT && sub != KSDATAFORMAT_SUBTYPE_PCM {
                    CoTaskMemFree(Some(fmt as *const c_void));
                    return Err("unsupported audio mix format".into());
                }
            }
            let flags = if loopback {
                AUDCLNT_STREAMFLAGS_LOOPBACK
            } else {
                0
            };
            // A long shared buffer keeps the polling reader from losing
            // packets when a frame takes a few extra milliseconds.
            let init = client.Initialize(AUDCLNT_SHAREMODE_SHARED, flags, 5_000_000, 0, fmt, None);
            CoTaskMemFree(Some(fmt as *const c_void));
            init.map_err(|e| format!("IAudioClient Initialize: {e}"))?;
            let capture: IAudioCaptureClient = client
                .GetService()
                .map_err(|e| format!("IAudioCaptureClient: {e}"))?;
            client.Start().map_err(|e| format!("audio Start: {e}"))?;
            Ok(Self {
                client,
                capture,
                rate,
                channels,
                float,
                bits,
                resampler: Resampler::new(rate),
            })
        }
    }

    /// Drain every queued packet. `sink` receives 48 kHz stereo frames.
    fn poll(&mut self, sink: &mut Vec<[f32; CHANNELS]>) {
        loop {
            let mut frames = match unsafe { self.capture.GetNextPacketSize() } {
                Ok(n) => n,
                Err(_) => return,
            };
            if frames == 0 {
                return;
            }
            let mut data: *mut u8 = std::ptr::null_mut();
            let mut flags = 0u32;
            unsafe {
                if self
                    .capture
                    .GetBuffer(&mut data, &mut frames, &mut flags, None, None)
                    .is_err()
                {
                    return;
                }
            }
            if frames == 0 {
                unsafe {
                    let _ = self.capture.ReleaseBuffer(0);
                }
                return;
            }
            let silent = flags & AUDCLNT_BUFFERFLAGS_SILENT.0 as u32 != 0 || data.is_null();
            let mut stereo = Vec::with_capacity(frames as usize);
            if silent {
                stereo.resize(frames as usize, [0.0; CHANNELS]);
            } else {
                let samples = frames as usize * self.channels;
                for i in 0..frames as usize {
                    let mut frame = [0.0f32; CHANNELS];
                    for ch in 0..CHANNELS.min(self.channels) {
                        let idx = i * self.channels + ch;
                        if idx >= samples {
                            break;
                        }
                        frame[ch] = unsafe { self.sample(data, idx) };
                    }
                    if self.channels == 1 {
                        frame[1] = frame[0];
                    }
                    stereo.push(frame);
                }
            }
            unsafe {
                let _ = self.capture.ReleaseBuffer(frames);
            }
            self.resampler.push(&stereo, sink);
        }
    }

    unsafe fn sample(&self, data: *const u8, idx: usize) -> f32 {
        if self.float {
            let p = data as *const f32;
            (*p.add(idx)).clamp(-1.0, 1.0)
        } else if self.bits <= 16 {
            let p = data as *const i16;
            *p.add(idx) as f32 / 32768.0
        } else {
            let p = data as *const i32;
            *p.add(idx) as f32 / 2_147_483_648.0
        }
    }
}

impl Drop for Device {
    fn drop(&mut self) {
        unsafe {
            let _ = self.client.Stop();
        }
    }
}

pub struct AudioCapture {
    devices: Vec<Device>,
    pending: Vec<i16>,
    frames_written: u64,
}

impl AudioCapture {
    /// `mode` is `system` (loopback), `mic` (microphone) or `both`.
    pub fn start(mode: &str) -> Result<Self, String> {
        let mut devices = Vec::new();
        let mut reasons = Vec::new();
        if mode == "system" || mode == "both" {
            match Device::open(true) {
                Ok(d) => devices.push(d),
                Err(e) => reasons.push(format!("system: {e}")),
            }
        }
        if mode == "mic" || mode == "both" {
            match Device::open(false) {
                Ok(d) => devices.push(d),
                Err(e) => reasons.push(format!("mic: {e}")),
            }
        }
        if devices.is_empty() {
            return Err(reasons.join("; "));
        }
        if !reasons.is_empty() {
            winpaste_core::error!(
                ">>> [REC] audio partially unavailable: {}",
                reasons.join("; ")
            );
        }
        winpaste_core::info!(
            ">>> [REC] audio {} device(s) at {} Hz -> 48 kHz stereo",
            devices.len(),
            devices.first().map(|d| d.rate).unwrap_or(0)
        );
        Ok(Self {
            devices,
            pending: Vec::new(),
            frames_written: 0,
        })
    }

    /// Poll the devices; when `discard` is set (pause) samples are dropped so
    /// the audio timeline stays aligned with the video.
    pub fn poll(&mut self, discard: bool) {
        let mut mixes: Vec<Vec<[f32; CHANNELS]>> =
            (0..self.devices.len()).map(|_| Vec::new()).collect();
        for (i, d) in self.devices.iter_mut().enumerate() {
            d.poll(&mut mixes[i]);
        }
        let frames = mixes.iter().map(|m| m.len()).max().unwrap_or(0);
        if frames == 0 {
            return;
        }
        if discard {
            return;
        }
        self.pending.reserve(frames * CHANNELS);
        for i in 0..frames {
            let mut l = 0.0f32;
            let mut r = 0.0f32;
            for m in &mixes {
                if let Some(f) = m.get(i) {
                    l += f[0];
                    r += f[1];
                }
            }
            self.pending.push((l.clamp(-1.0, 1.0) * 32767.0) as i16);
            self.pending.push((r.clamp(-1.0, 1.0) * 32767.0) as i16);
        }
    }

    /// Hand back at least ~100 ms of audio (or whatever is buffered).
    pub fn take(&mut self, min_frames: usize) -> Option<(Vec<i16>, i64, i64)> {
        let ready = self.pending.len() / CHANNELS;
        if ready < min_frames {
            return None;
        }
        Some(self.take_all())
    }

    pub fn flush(&mut self) -> Option<(Vec<i16>, i64, i64)> {
        if self.pending.is_empty() {
            return None;
        }
        Some(self.take_all())
    }

    fn take_all(&mut self) -> (Vec<i16>, i64, i64) {
        let frames = (self.pending.len() / CHANNELS) as u64;
        let pts = (self.frames_written as i64) * TICKS_PER_SECOND / SAMPLE_RATE as i64;
        let dur = (frames as i64) * TICKS_PER_SECOND / SAMPLE_RATE as i64;
        self.frames_written += frames;
        (std::mem::take(&mut self.pending), pts, dur.max(1))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn resampler_downsamples_44k_to_48k() {
        let mut r = Resampler::new(44_100);
        let input: Vec<[f32; CHANNELS]> = (0..4410).map(|i| [i as f32, i as f32]).collect();
        let mut out = Vec::new();
        r.push(&input, &mut out);
        // 4410 input frames at 44.1k are ~100 ms, i.e. ~4800 output frames.
        assert!((4700..=4900).contains(&out.len()), "len={}", out.len());
    }

    #[test]
    fn resampler_passes_48k_through() {
        let mut r = Resampler::new(48_000);
        let input = vec![[0.25, -0.25]; 480];
        let mut out = Vec::new();
        r.push(&input, &mut out);
        assert_eq!(out.len(), 480);
        assert_eq!(out[0], [0.25, -0.25]);
    }

    #[test]
    fn mode_without_audio_never_starts_a_device() {
        // An empty/unknown mode yields an empty capture, not a device.
        assert!(AudioCapture::start("off").is_err());
    }
}
