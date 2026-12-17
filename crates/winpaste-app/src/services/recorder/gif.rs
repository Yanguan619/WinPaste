//! MP4 -> GIF for short recordings.
//!
//! Decoding goes through the shared NV12 reader; frames are sampled on a
//! 100 ms grid. The GIF encoder's per-frame NeuQuant palette used to dominate
//! the save time, so this builds one adaptive palette for the whole clip from
//! a cheap first pass and then writes indexed frames against it. No color
//! quantization happens per frame.
//!
//! The remaining cost is per-frame work - NV12 conversion at the export size,
//! palette lookup and LZW. None of it depends on other frames, so frames are
//! converted and compressed in parallel waves and written in order. That is
//! why the container is written by hand here instead of through `gif::Encoder`,
//! which only compresses one frame at a time.

use std::fs::File;
use std::io::{BufWriter, Write};
use std::path::Path;
use std::time::{Duration, Instant};

use weezl::{encode::Encoder as LzwEncoder, BitOrder};

use super::frames::{Nv12Frame, RawFrame, VideoReader};

const GIF_FPS: i64 = 10;
const SAMPLE_MS: i64 = 1000 / GIF_FPS;
const GIF_MAX_WIDTH: u32 = 1280;
const GIF_MAX_FRAMES: usize = 1500;
const PALETTE_COLORS: usize = 256;
/// The palette pass only needs the clip's color distribution, so sampling it
/// at 320 px wide turns a 1080p decode into a fraction of the pixel work.
const PALETTE_SAMPLE_WIDTH: u32 = 320;
/// One bin per RGB555 color.
const HIST_BINS: usize = 1 << 15;
/// Upper bound on encoder threads. Beyond this the decode side becomes the
/// bottleneck and the extra threads only add scheduling noise.
const ENCODE_THREADS: usize = 8;
/// Frames buffered per parallel wave: 8 x 3 MB of 1080p NV12.
const WAVE_FRAMES: usize = 8;

fn gif_size(w: u32, h: u32) -> (u32, u32) {
    if w <= GIF_MAX_WIDTH || w == 0 {
        return (w.max(1), h.max(1));
    }
    let gh = ((h as f64) * (GIF_MAX_WIDTH as f64) / (w as f64)).round() as u32;
    (GIF_MAX_WIDTH, gh.max(1))
}

/// Transcode with a playback speed in `0.2..=2.0` (1.0 = real time).
pub fn convert_speed(src: &Path, dst: &Path, speed: f64) -> Result<usize, String> {
    let result = encode(src, dst, speed);
    if result.is_err() {
        let _ = std::fs::remove_file(dst);
    }
    result
}

fn encode(src: &Path, dst: &Path, speed: f64) -> Result<usize, String> {
    let speed = if speed.is_finite() && speed > 0.0 {
        speed.clamp(0.2, 2.0)
    } else {
        1.0
    };
    let mut reader = VideoReader::open(src)?;
    let (src_w, src_h) = reader.size();
    let (gw, gh) = gif_size(src_w, src_h);
    let (pw, ph) = palette_size(gw, gh);

    // Pass 1: sample the clip into one palette for all frames.
    let started = Instant::now();
    let mut hist = vec![0u32; HIST_BINS];
    let mut sampled = 0usize;
    let palette = build_palette(&mut reader, pw, ph, &mut hist, &mut sampled)?;
    let palette_time = started.elapsed();
    let lut_started = Instant::now();
    let lut = build_lut(&palette);
    let lut_time = lut_started.elapsed();
    if let Err(e) = reader.rewind() {
        winpaste_core::error!(">>> [REC] gif rewind failed, reopening source: {}", e);
        reader = VideoReader::open(src)?;
    }
    let encode_started = Instant::now();

    let file = File::create(dst).map_err(|e| format!("create {}: {e}", dst.display()))?;
    let mut out = BufWriter::with_capacity(1 << 20, file);
    write_header(&mut out, gw, gh, &palette)?;

    // Sample on a fixed 100 ms grid. Advancing the grid from the previous
    // sample's timestamp would drift by a whole source frame whenever the
    // frame lands just before the next boundary.
    let mut next_ms = 0i64;
    let mut written = 0usize;
    let mut decoded = 0usize;
    let mut last_written_ms = 0i64;
    let mut decode_time = Duration::ZERO;
    let mut encode_time = Duration::ZERO;
    let mut write_time = Duration::ZERO;
    // GIF delays are per frame, so the next sample's timestamp decides the
    // current frame's delay.
    let mut pending: Option<(Vec<u8>, i64)> = None;

    loop {
        let t = Instant::now();
        let mut wave: Vec<Nv12Frame> = Vec::with_capacity(WAVE_FRAMES);
        let mut stamps: Vec<i64> = Vec::with_capacity(WAVE_FRAMES);
        while wave.len() < WAVE_FRAMES && decoded < GIF_MAX_FRAMES {
            let Some(frame) = next_sample(&mut reader, &mut next_ms)? else {
                break;
            };
            stamps.push(frame.time / 10_000);
            wave.push(frame.to_nv12()?);
            decoded += 1;
        }
        decode_time += t.elapsed();
        if wave.is_empty() {
            break;
        }
        let t = Instant::now();
        let compressed = encode_wave(&wave, gw, gh, &lut)?;
        encode_time += t.elapsed();
        let t = Instant::now();
        for (indices, ts_ms) in compressed.into_iter().zip(stamps) {
            let Some((prev, prev_ts)) = pending.replace((indices, ts_ms)) else {
                continue;
            };
            write_frame(
                &mut out,
                &prev,
                gw,
                gh,
                scaled_delay_cs(ts_ms - prev_ts, speed),
            )?;
            last_written_ms = prev_ts;
            written += 1;
        }
        write_time += t.elapsed();
    }

    if let Some((indices, _)) = pending {
        let t = Instant::now();
        write_frame(
            &mut out,
            &indices,
            gw,
            gh,
            scaled_delay_cs(SAMPLE_MS, speed),
        )?;
        write_time += t.elapsed();
        written += 1;
    }

    // Trailer, then an explicit flush so disk errors surface here.
    out.write_all(&[0x3B])
        .map_err(|e| format!("gif trailer: {e}"))?;
    out.flush().map_err(|e| format!("gif flush: {e}"))?;
    if written == 0 {
        let _ = std::fs::remove_file(dst);
        return Err("no frames decoded".into());
    }
    winpaste_core::info!(
        ">>> [REC] gif sampled {} frames, wrote {} up to {:.2}s @{:.2}x \
         (palette {:.2}s, lut {:.2}s, encode {:.2}s)",
        decoded,
        written,
        last_written_ms as f64 / 1000.0,
        speed,
        palette_time.as_secs_f64(),
        lut_time.as_secs_f64(),
        encode_started.elapsed().as_secs_f64()
    );
    winpaste_core::info!(
        ">>> [REC] gif breakdown: decode {:.2}s, convert+index+lzw {:.2}s ({} threads), \
         write {:.2}s",
        decode_time.as_secs_f64(),
        encode_time.as_secs_f64(),
        worker_count(sampled),
        write_time.as_secs_f64()
    );
    Ok(written)
}

fn next_sample(reader: &mut VideoReader, next_ms: &mut i64) -> Result<Option<RawFrame>, String> {
    while let Some(frame) = reader.next_raw()? {
        let ts_ms = frame.time / 10_000;
        if ts_ms < *next_ms {
            continue;
        }
        while *next_ms <= ts_ms {
            *next_ms += SAMPLE_MS;
        }
        return Ok(Some(frame));
    }
    Ok(None)
}

fn build_palette(
    reader: &mut VideoReader,
    pw: u32,
    ph: u32,
    hist: &mut [u32],
    sampled: &mut usize,
) -> Result<Vec<u8>, String> {
    let mut next_ms = 0i64;
    let sample_started = Instant::now();
    loop {
        let mut wave: Vec<Nv12Frame> = Vec::with_capacity(WAVE_FRAMES);
        while wave.len() < WAVE_FRAMES && *sampled < GIF_MAX_FRAMES {
            let Some(frame) = next_sample(reader, &mut next_ms)? else {
                break;
            };
            wave.push(frame.to_nv12()?);
            *sampled += 1;
        }
        if wave.is_empty() {
            break;
        }
        let hists = parallel_each(&wave, |frame| {
            let image = frame.to_rgba_nearest(pw, ph)?;
            let mut local = vec![0u32; HIST_BINS];
            for px in image.pixels() {
                local[rgb555(px.0[0], px.0[1], px.0[2]) as usize] += 1;
            }
            Ok(local)
        })?;
        for local in hists {
            for (dst, add) in hist.iter_mut().zip(local) {
                *dst += add;
            }
        }
    }
    if *sampled == 0 {
        return Err("no frames decoded".into());
    }
    let sampled_time = sample_started.elapsed();
    let cut_started = Instant::now();
    let palette = median_cut(hist);
    winpaste_core::info!(
        ">>> [REC] gif palette sample {:.2}s, median cut {:.2}s",
        sampled_time.as_secs_f64(),
        cut_started.elapsed().as_secs_f64()
    );
    Ok(palette)
}

fn palette_size(w: u32, h: u32) -> (u32, u32) {
    let pw = w.min(PALETTE_SAMPLE_WIDTH).max(1);
    let ph = ((h as u64 * pw as u64 + w as u64 / 2) / w.max(1) as u64).max(1) as u32;
    (pw, ph)
}

/// Median cut over the RGB555 histogram. The boxes' weighted mean colors
/// cover the clip's actual palette, which is much better than a fixed cube
/// for UI text and antialiasing while still being a one-time cost.
fn median_cut(hist: &[u32]) -> Vec<u8> {
    let bins: Vec<(u16, u32)> = hist
        .iter()
        .enumerate()
        .filter(|(_, count)| **count > 0)
        .map(|(key, count)| (key as u16, *count))
        .collect();
    if bins.is_empty() {
        return vec![0; PALETTE_COLORS * 3];
    }

    let mut boxes = vec![ColorBox::new(bins)];
    while boxes.len() < PALETTE_COLORS {
        let Some(index) = boxes
            .iter()
            .enumerate()
            .filter(|(_, b)| b.bins.len() > 1)
            .max_by_key(|(_, b)| b.score)
            .map(|(i, _)| i)
        else {
            break;
        };
        let mut chosen = boxes.swap_remove(index);
        if let Some(rest) = chosen.split() {
            boxes.push(chosen);
            boxes.push(rest);
        } else {
            boxes.push(chosen);
            break;
        }
    }

    let mut palette = Vec::with_capacity(PALETTE_COLORS * 3);
    for b in &boxes {
        palette.extend_from_slice(&b.average());
    }
    palette.resize(PALETTE_COLORS * 3, 0);
    palette
}

#[derive(Clone)]
struct ColorBox {
    bins: Vec<(u16, u32)>,
    weight: u64,
    extents: [u8; 3],
    score: u64,
}

impl ColorBox {
    fn new(bins: Vec<(u16, u32)>) -> Self {
        let weight = bins.iter().map(|(_, count)| *count as u64).sum();
        if bins.is_empty() {
            return Self {
                bins,
                weight,
                extents: [0; 3],
                score: 0,
            };
        }
        let mut min = [31u8; 3];
        let mut max = [0u8; 3];
        for (key, _) in &bins {
            for ch in 0..3 {
                let v = channel(*key, ch);
                min[ch] = min[ch].min(v);
                max[ch] = max[ch].max(v);
            }
        }
        let extents = [max[0] - min[0], max[1] - min[1], max[2] - min[2]];
        let extent = extents.iter().copied().max().unwrap_or(0) as u64 + 1;
        Self {
            bins,
            weight,
            extents,
            score: weight.saturating_mul(extent),
        }
    }

    fn split(&mut self) -> Option<Self> {
        if self.bins.len() < 2 {
            return None;
        }
        let extents = self.extents;
        let widest = if extents[0] >= extents[1] && extents[0] >= extents[2] {
            0
        } else if extents[1] >= extents[2] {
            1
        } else {
            2
        };
        self.bins
            .sort_unstable_by_key(|(key, _)| channel(*key, widest));

        let half = self.weight / 2;
        let mut acc = 0u64;
        let mut split = 0usize;
        for (i, (_, count)) in self.bins.iter().enumerate() {
            acc += *count as u64;
            if acc >= half {
                split = i + 1;
                break;
            }
        }
        split = split.clamp(1, self.bins.len() - 1);
        let rest = self.bins.split_off(split);
        let rest = Self::new(rest);
        *self = Self::new(std::mem::take(&mut self.bins));
        Some(rest)
    }

    fn average(&self) -> [u8; 3] {
        let mut sums = [0u64; 3];
        for (key, count) in &self.bins {
            let count = *count as u64;
            for (ch, sum) in sums.iter_mut().enumerate() {
                *sum += channel(*key, ch) as u64 * count;
            }
        }
        let weight = self.weight.max(1);
        [
            expand5(((sums[0] + weight / 2) / weight) as u8),
            expand5(((sums[1] + weight / 2) / weight) as u8),
            expand5(((sums[2] + weight / 2) / weight) as u8),
        ]
    }
}

fn build_lut(palette: &[u8]) -> Vec<u8> {
    let mut lut = vec![0u8; HIST_BINS];
    for (key, slot) in lut.iter_mut().enumerate() {
        let r = expand5(((key >> 10) & 31) as u8) as i32;
        let g = expand5(((key >> 5) & 31) as u8) as i32;
        let b = expand5((key & 31) as u8) as i32;
        let mut best = 0u8;
        let mut best_distance = i32::MAX;
        for (i, color) in palette.chunks_exact(3).enumerate() {
            let dr = r - color[0] as i32;
            let dg = g - color[1] as i32;
            let db = b - color[2] as i32;
            let distance = dr * dr + dg * dg + db * db;
            if distance < best_distance {
                best_distance = distance;
                best = i as u8;
                if distance == 0 {
                    break;
                }
            }
        }
        *slot = best;
    }
    lut
}

fn rgb555(r: u8, g: u8, b: u8) -> u16 {
    (((r as u16) >> 3) << 10) | (((g as u16) >> 3) << 5) | ((b as u16) >> 3)
}

fn channel(key: u16, ch: usize) -> u8 {
    match ch {
        0 => ((key >> 10) & 31) as u8,
        1 => ((key >> 5) & 31) as u8,
        _ => (key & 31) as u8,
    }
}

fn expand5(v: u8) -> u8 {
    ((v as u16 * 255 + 15) / 31) as u8
}

fn scaled_delay_cs(delay_ms: i64, speed: f64) -> u64 {
    let scaled = ((delay_ms as f64) / speed).round() as i64;
    ((scaled.clamp(10, 1000) + 5) / 10).clamp(1, 100) as u64
}

/// Thread count for one wave, capped so a 32-core desktop does not spend more
/// time waking threads than encoding frames.
fn worker_count(frames: usize) -> usize {
    let cpus = std::thread::available_parallelism()
        .map(|n| n.get())
        .unwrap_or(1);
    cpus.min(ENCODE_THREADS).min(frames).max(1)
}

/// Convert, index and LZW-compress every frame in `frames`, splitting the work
/// across a scoped thread pool. Results come back in input order.
fn parallel_each<T: Send>(
    frames: &[Nv12Frame],
    work: impl Fn(&Nv12Frame) -> Result<T, String> + Sync,
) -> Result<Vec<T>, String> {
    let threads = worker_count(frames.len());
    if threads <= 1 {
        return frames.iter().map(work).collect();
    }
    let per = frames.len().div_ceil(threads);
    let mut slots: Vec<Option<T>> = frames.iter().map(|_| None).collect();
    let mut first_err: Option<String> = None;
    std::thread::scope(|scope| {
        let mut handles = Vec::with_capacity(threads);
        for (chunk, out) in frames.chunks(per).zip(slots.chunks_mut(per)) {
            let work = &work;
            handles.push(scope.spawn(move || -> Result<(), String> {
                for (frame, slot) in chunk.iter().zip(out.iter_mut()) {
                    *slot = Some(work(frame)?);
                }
                Ok(())
            }));
        }
        for handle in handles {
            let res = handle
                .join()
                .unwrap_or_else(|_| Err("gif worker panicked".to_string()));
            if let Err(e) = res {
                first_err.get_or_insert(e);
            }
        }
    });
    if let Some(e) = first_err {
        return Err(e);
    }
    slots
        .into_iter()
        .collect::<Option<Vec<T>>>()
        .ok_or_else(|| "gif worker left a frame unencoded".to_string())
}

fn encode_wave(frames: &[Nv12Frame], gw: u32, gh: u32, lut: &[u8]) -> Result<Vec<Vec<u8>>, String> {
    parallel_each(frames, |frame| {
        let indices = frame.map_sized(gw, gh, |c| lut[rgb555(c[0], c[1], c[2]) as usize])?;
        lzw_encode(&indices)
    })
}

fn lzw_encode(indices: &[u8]) -> Result<Vec<u8>, String> {
    let mut encoder = LzwEncoder::new(BitOrder::Lsb, 8);
    encoder.encode(indices).map_err(|e| format!("gif lzw: {e}"))
}

fn io_err(e: std::io::Error) -> String {
    format!("gif write: {e}")
}

/// GIF89a header, a 256-entry global color table and the NETSCAPE2.0 loop
/// block. Written directly so the frames themselves can be compressed on
/// worker threads before they are appended in order.
fn write_header(w: &mut impl Write, gw: u32, gh: u32, palette: &[u8]) -> Result<(), String> {
    w.write_all(b"GIF89a").map_err(io_err)?;
    w.write_all(&(gw as u16).to_le_bytes()).map_err(io_err)?;
    w.write_all(&(gh as u16).to_le_bytes()).map_err(io_err)?;
    // Global table present, 8-bit color resolution, 256 entries.
    w.write_all(&[0xF7, 0x00, 0x00]).map_err(io_err)?;
    w.write_all(palette).map_err(io_err)?;
    w.write_all(&[0x21, 0xFF, 0x0B]).map_err(io_err)?;
    w.write_all(b"NETSCAPE2.0").map_err(io_err)?;
    w.write_all(&[0x03, 0x01, 0x00, 0x00, 0x00])
        .map_err(io_err)?;
    Ok(())
}

fn write_frame(
    w: &mut impl Write,
    data: &[u8],
    gw: u32,
    gh: u32,
    delay_cs: u64,
) -> Result<(), String> {
    // Graphic control extension: dispose = 1 (leave in place), no transparency.
    let mut gce = [0u8; 8];
    gce[0] = 0x21;
    gce[1] = 0xF9;
    gce[2] = 0x04;
    gce[3] = 0x04;
    gce[4..6].copy_from_slice(&(delay_cs as u16).to_le_bytes());
    w.write_all(&gce).map_err(io_err)?;

    // Image descriptor: full canvas, no local table, not interlaced.
    let mut header = [0u8; 10];
    header[0] = 0x2C;
    header[5..7].copy_from_slice(&(gw as u16).to_le_bytes());
    header[7..9].copy_from_slice(&(gh as u16).to_le_bytes());
    w.write_all(&header).map_err(io_err)?;

    // 8-bit indices, then the LZW stream in <=255 byte sub-blocks.
    w.write_all(&[8]).map_err(io_err)?;
    for block in data.chunks(255) {
        w.write_all(&[block.len() as u8]).map_err(io_err)?;
        w.write_all(block).map_err(io_err)?;
    }
    w.write_all(&[0x00]).map_err(io_err)?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::services::recorder::encode::{init, shutdown, Encoder, TICKS_PER_SECOND};
    use std::time::{SystemTime, UNIX_EPOCH};

    fn temp_path(ext: &str) -> std::path::PathBuf {
        let n = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        std::env::temp_dir().join(format!("winpaste-gif-{n}.{ext}"))
    }

    fn write_clip(mp4: &Path) {
        let mut enc = Encoder::new(mp4, 64, 48, 60).expect("encoder");
        for i in 0..60u32 {
            let mut pix = vec![0u8; 64 * 48 * 4];
            for y in 0..48u32 {
                for x in 0..64u32 {
                    let off = ((y * 64 + x) * 4) as usize;
                    if x < 32 && y < 24 {
                        pix[off] = 0;
                        pix[off + 1] = 0;
                        pix[off + 2] = 255;
                    } else {
                        pix[off] = 255;
                        pix[off + 1] = 0;
                        pix[off + 2] = 0;
                    }
                    pix[off + 3] = 255;
                }
            }
            enc.write(
                &pix,
                i as i64 * TICKS_PER_SECOND / 60,
                TICKS_PER_SECOND / 60,
            )
            .expect("write");
        }
        enc.finish().expect("finalize");
    }

    #[test]
    fn converts_an_mp4() {
        use image::{AnimationDecoder, ImageDecoder};

        init().expect("mf init");
        let mp4 = temp_path("mp4");
        let out = temp_path("gif");
        write_clip(&mp4);

        let frames = convert_speed(&mp4, &out, 1.0).expect("gif");
        // 1 second at 10 fps, give or take the sampling grid.
        assert!((8..=12).contains(&frames), "gif has {frames} frames");
        let data = std::fs::read(&out).expect("read gif");
        assert!(data.starts_with(b"GIF89a"), "not a gif: {:?}", &data[..6]);
        assert_eq!(data.last(), Some(&0x3B), "missing gif trailer");

        // The hand-written container must stay decodable frame by frame, not
        // just as a single still: a broken sub-block split or a missing delay
        // would pass an `image::open` check but fail here.
        let decoder = image::codecs::gif::GifDecoder::new(std::io::BufReader::new(
            std::fs::File::open(&out).expect("open gif"),
        ))
        .expect("gif decoder");
        assert_eq!(decoder.dimensions(), (64, 48));
        let decoded: Vec<_> = decoder.into_frames().collect_frames().expect("gif frames");
        assert_eq!(decoded.len(), frames, "decoded frame count");
        let (num, den) = decoded[0].delay().numer_denom_ms();
        let ms = num / den.max(1);
        assert!((50..=150).contains(&ms), "unexpected frame delay {ms} ms");

        // The decoded frame must still be the right way up and in RGB order:
        // a flipped or BGR-swapped pipeline shows blue in the top-left.
        let first = image::open(&out).expect("decode gif").to_rgba8();
        let top_left = first.get_pixel(8, 8).0;
        let bottom_right = first.get_pixel(56, 40).0;
        assert!(
            top_left[0] > 180 && top_left[2] < 80,
            "top-left should be red, got {top_left:?}"
        );
        assert!(
            bottom_right[2] > 180 && bottom_right[0] < 80,
            "bottom-right should be blue, got {bottom_right:?}"
        );

        let _ = std::fs::remove_file(&mp4);
        let _ = std::fs::remove_file(&out);
        shutdown();
    }

    #[test]
    fn lzw_round_trips() {
        let pixels: Vec<u8> = (0..4096u32).map(|i| (i * 7 % 256) as u8).collect();
        let packed = lzw_encode(&pixels).expect("encode");
        let mut decoder = weezl::decode::Decoder::new(BitOrder::Lsb, 8);
        let out = decoder.decode(&packed).expect("decode");
        assert_eq!(out, pixels);
    }

    #[test]
    fn speed_scales_the_frame_delay() {
        assert_eq!(scaled_delay_cs(100, 2.0), 5);
        assert_eq!(scaled_delay_cs(100, 0.5), 20);
        assert_eq!(scaled_delay_cs(100, 1.0), 10);
        assert_eq!(scaled_delay_cs(100, 0.2), 50);
    }

    #[test]
    #[ignore = "benchmark: set WINPASTE_GIF_BENCH to an MP4 path"]
    fn benchmarks_a_real_clip() {
        let src = std::env::var("WINPASTE_GIF_BENCH").expect("WINPASTE_GIF_BENCH");
        init().expect("mf init");
        let out = temp_path("gif");
        let started = std::time::Instant::now();
        let frames = convert_speed(Path::new(&src), &out, 1.0).expect("gif");
        println!(
            ">>> gif {frames} frames in {:.2}s",
            started.elapsed().as_secs_f64()
        );
        let _ = std::fs::remove_file(&out);
        shutdown();
    }
}
