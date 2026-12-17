//! Animated WebP export.
//!
//! `image`'s pure-Rust WebP encoder only writes still VP8L images, so each
//! sampled frame is encoded losslessly and wrapped into the animated RIFF
//! container (VP8X + ANIM + ANMF) here. No libwebp/ffmpeg dependency.

use std::io::Write;
use std::path::Path;

use image::codecs::webp::WebPEncoder;
use image::{ExtendedColorType, RgbaImage};

use super::frames::VideoReader;

const WEBP_FPS: i64 = 10;
const WEBP_MAX_WIDTH: u32 = 1280;
const WEBP_MAX_FRAMES: usize = 300;

pub fn convert_speed(src: &Path, dst: &Path, speed: f64) -> Result<usize, String> {
    let speed = if speed.is_finite() && speed > 0.0 {
        speed.clamp(0.2, 2.0)
    } else {
        1.0
    };
    let mut reader = VideoReader::open(src)?;
    let (sw, sh) = reader.size();
    let (tw, th) = webp_size(sw, sh);
    let interval_ms = 1000 / WEBP_FPS;
    let mut next_ms = 0i64;
    let mut frames: Vec<(Vec<u8>, u32)> = Vec::new();
    let mut decoded = 0usize;

    while let Some(frame) = reader.next_raw()? {
        decoded += 1;
        let ts_ms = frame.time / 10_000;
        if ts_ms < next_ms {
            continue;
        }
        while next_ms <= ts_ms {
            next_ms += interval_ms;
        }
        let img = frame.to_rgba_sized(tw, th)?;
        let delay = ((interval_ms as f64) / speed).round().clamp(10.0, 1000.0) as u32;
        let payload = encode_still(&img)?;
        frames.push((payload, delay));
        if frames.len() >= WEBP_MAX_FRAMES {
            winpaste_core::error!(
                ">>> [REC] webp capped at {} frames ({:.1}s)",
                WEBP_MAX_FRAMES,
                frames.len() as f64 / WEBP_FPS as f64
            );
            break;
        }
    }

    if decoded == 0 || frames.is_empty() {
        return Err("no frames decoded".into());
    }
    let count = frames.len();
    write_animation(dst, tw, th, &frames)?;
    Ok(count)
}

fn webp_size(w: u32, h: u32) -> (u32, u32) {
    if w <= WEBP_MAX_WIDTH || w == 0 {
        return (w.max(1), h.max(1));
    }
    let nh = ((h as f64) * (WEBP_MAX_WIDTH as f64) / (w as f64)).round() as u32;
    (WEBP_MAX_WIDTH, nh.max(1))
}

/// Returns the raw VP8L chunk payload from the still WebP file.
fn encode_still(img: &RgbaImage) -> Result<Vec<u8>, String> {
    let (w, h) = img.dimensions();
    let mut rgb = Vec::with_capacity((w * h * 3) as usize);
    for px in img.pixels() {
        rgb.extend_from_slice(&px.0[..3]);
    }
    let mut out = Vec::new();
    WebPEncoder::new_lossless(&mut out)
        .encode(&rgb, w, h, ExtendedColorType::Rgb8)
        .map_err(|e| format!("webp frame: {e}"))?;
    // "RIFF" + size + "WEBP" + "VP8L" + size
    if out.len() < 20 || &out[0..4] != b"RIFF" || &out[8..12] != b"WEBP" || &out[12..16] != b"VP8L"
    {
        return Err("unexpected webp container".into());
    }
    let size = u32::from_le_bytes([out[16], out[17], out[18], out[19]]) as usize;
    if out.len() < 20 + size {
        return Err("truncated webp chunk".into());
    }
    Ok(out[20..20 + size].to_vec())
}

fn write_animation(
    dst: &Path,
    width: u32,
    height: u32,
    frames: &[(Vec<u8>, u32)],
) -> Result<(), String> {
    let mut body = Vec::new();

    // VP8X: animation flag + canvas size.
    let mut vp8x = Vec::with_capacity(10);
    vp8x.extend_from_slice(&[0x02, 0x00, 0x00, 0x00]);
    put_u24(&mut vp8x, width.saturating_sub(1));
    put_u24(&mut vp8x, height.saturating_sub(1));
    chunk(&mut body, b"VP8X", &vp8x);

    // ANIM: transparent background, loop forever.
    let mut anim = Vec::with_capacity(6);
    anim.extend_from_slice(&[0, 0, 0, 0]);
    anim.extend_from_slice(&0u16.to_le_bytes());
    chunk(&mut body, b"ANIM", &anim);

    for (payload, delay) in frames {
        let mut frame = Vec::with_capacity(16 + payload.len() + 8);
        put_u24(&mut frame, 0); // x / 2
        put_u24(&mut frame, 0); // y / 2
        put_u24(&mut frame, width.saturating_sub(1));
        put_u24(&mut frame, height.saturating_sub(1));
        put_u24(&mut frame, (*delay).min(0x00FF_FFFF));
        frame.push(0x01); // do not blend: every frame is the full canvas
        chunk(&mut frame, b"VP8L", payload);
        chunk(&mut body, b"ANMF", &frame);
    }

    let mut file =
        std::fs::File::create(dst).map_err(|e| format!("create {}: {e}", dst.display()))?;
    file.write_all(b"RIFF").map_err(|e| e.to_string())?;
    let riff_size = (body.len() + 4) as u32;
    file.write_all(&riff_size.to_le_bytes())
        .map_err(|e| e.to_string())?;
    file.write_all(b"WEBP").map_err(|e| e.to_string())?;
    file.write_all(&body).map_err(|e| e.to_string())?;
    Ok(())
}

fn chunk(out: &mut Vec<u8>, id: &[u8; 4], data: &[u8]) {
    out.extend_from_slice(id);
    out.extend_from_slice(&(data.len() as u32).to_le_bytes());
    out.extend_from_slice(data);
    if data.len() % 2 == 1 {
        out.push(0);
    }
}

fn put_u24(out: &mut Vec<u8>, v: u32) {
    out.push((v & 0xFF) as u8);
    out.push(((v >> 8) & 0xFF) as u8);
    out.push(((v >> 16) & 0xFF) as u8);
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::services::recorder::encode::{init, shutdown, Encoder, TICKS_PER_SECOND};
    use std::io::BufReader;
    use std::time::{SystemTime, UNIX_EPOCH};

    fn temp_path(ext: &str) -> std::path::PathBuf {
        let n = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        std::env::temp_dir().join(format!("winpaste-webp-{n}.{ext}"))
    }

    #[test]
    fn converts_an_mp4_to_animated_webp() {
        init().expect("mf init");
        let mp4 = temp_path("mp4");
        let out = temp_path("webp");
        let mut enc = Encoder::new(&mp4, 64, 48, 30).expect("encoder");
        for i in 0..30u32 {
            let mut pix = vec![0u8; 64 * 48 * 4];
            for y in 0..48u32 {
                for x in 0..64u32 {
                    let off = ((y * 64 + x) * 4) as usize;
                    pix[off] = (x * 4) as u8;
                    pix[off + 1] = (y * 5) as u8;
                    pix[off + 2] = (i * 8) as u8;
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
        enc.finish().expect("finish");

        let frames = convert_speed(&mp4, &out, 1.0).expect("webp");
        assert!((8..=12).contains(&frames), "webp has {frames} frames");
        let file = std::fs::File::open(&out).expect("open");
        let mut dec = image_webp::WebPDecoder::new(BufReader::new(file)).expect("decoder");
        assert!(dec.is_animated());
        assert_eq!(dec.num_frames() as usize, frames);
        assert!(!dec.has_alpha(), "opaque RGB frames should not carry alpha");
        let mut buf = vec![0u8; dec.output_buffer_size().expect("buffer size")];
        assert_eq!(buf.len(), 64 * 48 * 3);
        dec.read_image(&mut buf).expect("first frame");
        // First pixel is black; a BGR-swapped pipeline would still be black,
        // so check a pixel with distinct channels instead (x=16, y=8).
        let o = (8 * 64 + 16) * 3;
        let px = &buf[o..o + 3];
        assert!(
            px[0] < 4 && (px[1] as i32 - 40).abs() <= 3 && (px[2] as i32 - 64).abs() <= 3,
            "unexpected pixel {px:?}"
        );
        let _ = std::fs::remove_file(&mp4);
        let _ = std::fs::remove_file(&out);
        shutdown();
    }
}
