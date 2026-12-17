//! Re-encode an MP4 with scaled timestamps for the 0.2x..2x export.
//!
//! The recorder writes real-time timestamps while capturing; the speed is
//! chosen after the fact, so the only dependency-free option is a single
//! decode + encode pass. Video and audio (when present) keep their relative
//! timing: both timelines are divided by the same factor.

use std::path::Path;

use super::encode::{Encoder, TICKS_PER_SECOND};
use super::frames::{AudioReader, VideoReader};

type AudioSample = (Vec<i16>, i64, i64);

pub fn export(src: &Path, dst: &Path, speed: f64) -> Result<usize, String> {
    let speed = if speed.is_finite() && speed > 0.0 {
        speed.clamp(0.2, 2.0)
    } else {
        1.0
    };
    let mut reader = VideoReader::open(src)?;
    let (w, h) = reader.size();
    if w == 0 || h == 0 {
        return Err("source has no size".into());
    }

    let mut audio = AudioReader::open(src).ok();
    let mut lookahead: Option<AudioSample> = None;
    let mut enc: Option<Encoder> = None;
    let mut base = 0i64;
    let mut frames = 0usize;

    while let Some(frame) = reader.next()? {
        if frame.image.width() != w || frame.image.height() != h {
            // The recorder never changes size mid-session; skip a stray frame
            // instead of failing the whole export.
            continue;
        }
        if frames == 0 {
            base = frame.time;
            let dur = frame.duration.max(1);
            let fps = ((TICKS_PER_SECOND as f64 / dur as f64).round() as u32).clamp(10, 120);
            let created = match audio {
                Some(_) => match Encoder::new_with_audio(dst, w, h, fps) {
                    Ok(enc) => enc,
                    Err(e) => {
                        winpaste_core::error!(
                            ">>> [REC] retime AAC unavailable, exporting silent: {}",
                            e
                        );
                        audio = None;
                        Encoder::new(dst, w, h, fps)?
                    }
                },
                None => Encoder::new(dst, w, h, fps)?,
            };
            enc = Some(created);
        }
        let rel = (frame.time - base).max(0);
        let pts = ((rel as f64) / speed).round() as i64;
        let dur = (((frame.duration.max(1)) as f64) / speed).round().max(1.0) as i64;
        let mut bgra = frame.image.into_raw();
        for px in bgra.chunks_exact_mut(4) {
            px.swap(0, 2);
        }
        let Some(encoder) = enc.as_mut() else {
            return Err("encoder was not created".into());
        };
        encoder.write(&bgra, pts, dur)?;
        feed_audio(
            encoder,
            &mut audio,
            &mut lookahead,
            base,
            speed,
            pts + 500_000,
            false,
        )?;
        frames += 1;
    }
    let Some(mut encoder) = enc.take() else {
        return Err("no frames decoded".into());
    };
    feed_audio(
        &mut encoder,
        &mut audio,
        &mut lookahead,
        base,
        speed,
        0,
        true,
    )?;
    encoder.finish()?;
    Ok(frames)
}

/// Write decoded audio samples whose scaled time is at or before `until`.
fn feed_audio(
    enc: &mut Encoder,
    audio: &mut Option<AudioReader>,
    lookahead: &mut Option<AudioSample>,
    base: i64,
    speed: f64,
    until: i64,
    all: bool,
) -> Result<(), String> {
    loop {
        if lookahead.is_none() {
            *lookahead = match audio.as_mut() {
                Some(reader) => reader.next()?,
                None => None,
            };
        }
        let Some((_, ts, _)) = lookahead.as_ref() else {
            break;
        };
        let rel = (*ts - base).max(0);
        let pts = ((rel as f64) / speed).round() as i64;
        if !all && pts > until {
            break;
        }
        let (pcm, ts, dur) = lookahead.take().unwrap();
        let rel = (ts - base).max(0);
        let pts = ((rel as f64) / speed).round() as i64;
        let dur = ((dur as f64) / speed).round().max(1.0) as i64;
        enc.write_audio(&pcm, pts, dur)?;
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::services::recorder::encode::{init, shutdown};
    use std::time::{SystemTime, UNIX_EPOCH};

    fn temp_path(ext: &str) -> std::path::PathBuf {
        let n = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        std::env::temp_dir().join(format!("winpaste-retime-{n}.{ext}"))
    }

    #[test]
    fn halves_the_timeline_at_double_speed() {
        init().expect("mf init");
        let src = temp_path("mp4");
        let dst = temp_path("mp4");
        let mut enc = Encoder::new(&src, 64, 48, 30).expect("encoder");
        for i in 0..30u32 {
            let mut pix = vec![0u8; 64 * 48 * 4];
            for px in pix.chunks_exact_mut(4) {
                px[0] = (i * 8) as u8;
                px[3] = 255;
            }
            enc.write(
                &pix,
                i as i64 * TICKS_PER_SECOND / 30,
                TICKS_PER_SECOND / 30,
            )
            .expect("write");
        }
        enc.finish().expect("finish");

        let frames = export(&src, &dst, 2.0).expect("retime");
        assert_eq!(frames, 30);
        let mut reader = VideoReader::open(&dst).expect("reader");
        let (mut first, mut last) = (None, 0);
        while let Some(f) = reader.next().expect("frame") {
            if first.is_none() {
                first = Some(f.time);
            }
            last = f.time;
        }
        let span = (last - first.unwrap_or(0)) as f64 / TICKS_PER_SECOND as f64;
        // 29 frames at 1/60 s after 2x speed.
        assert!((0.44..=0.52).contains(&span), "span {span}");
        let _ = std::fs::remove_file(&src);
        let _ = std::fs::remove_file(&dst);
        shutdown();
    }
}
