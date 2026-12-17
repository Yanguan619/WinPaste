//! Live annotation layer for window capture.
//!
//! The mygo overlay draws annotations on top of the recorded window, but WGC
//! captures the window surface only, so those pixels never reach the encoder.
//! The UI therefore renders the same marks into a transparent PNG and bumps a
//! version counter; this module rescales the layer to the encoded frame once
//! per version and alpha-blends it into each frame.
//!
//! Region recordings do not use this layer: the overlay is a normal layered
//! window and DXGI desktop duplication already sees it, so compositing here
//! would draw every mark twice.

use std::path::PathBuf;

use image::RgbaImage;

#[derive(Default)]
pub struct AnnotLayer {
    path: Option<PathBuf>,
    version: u64,
    loaded: u64,
    scaled: Option<RgbaImage>,
    /// Inclusive-exclusive bounds of pixels with alpha > 0.
    bbox: Option<(u32, u32, u32, u32)>,
}

impl AnnotLayer {
    pub fn set(&mut self, path: PathBuf, version: u64) {
        if path.as_os_str().is_empty() {
            self.path = None;
            self.version = 0;
            self.loaded = 0;
            self.scaled = None;
            self.bbox = None;
            return;
        }
        if self.version == version && self.path.as_ref() == Some(&path) {
            return;
        }
        self.path = Some(path);
        self.version = version;
    }

    fn refresh(&mut self, w: u32, h: u32) {
        if self.loaded == self.version || self.version == 0 || w == 0 || h == 0 {
            return;
        }
        let Some(path) = self.path.clone() else {
            return;
        };
        let img = match image::open(&path) {
            Ok(img) => img.to_rgba8(),
            Err(e) => {
                // The UI rewrites the file between versions; a transient read
                // failure just keeps the previous layer for another frame.
                winpaste_core::error!(">>> [REC] annotation layer {}: {}", path.display(), e);
                return;
            }
        };
        let (iw, ih) = img.dimensions();
        let scaled = if iw == w && ih == h {
            img
        } else {
            image::imageops::resize(&img, w, h, image::imageops::FilterType::Triangle)
        };
        self.bbox = alpha_bbox(&scaled);
        self.scaled = Some(scaled);
        self.loaded = self.version;
        winpaste_core::info!(
            ">>> [REC] annotation layer v{} {}x{} -> {}x{}",
            self.version,
            iw,
            ih,
            w,
            h
        );
    }

    /// Alpha-blend the current layer into a top-down BGRA frame.
    pub fn composite(&mut self, pix: &mut [u8], w: u32, h: u32) {
        if self.version == 0 || self.path.is_none() {
            return;
        }
        self.refresh(w, h);
        let Some(layer) = self.scaled.as_ref() else {
            return;
        };
        let Some((x0, y0, x1, y1)) = self.bbox else {
            return;
        };
        let stride = (w * 4) as usize;
        if pix.len() < stride * h as usize {
            return;
        }
        let src = layer.as_raw();
        for y in y0..y1 {
            let row = y as usize * stride;
            for x in x0..x1 {
                let s = row + x as usize * 4;
                let a = src[s + 3] as u32;
                if a == 0 {
                    continue;
                }
                let d = s;
                if a == 255 {
                    // PNG layers are RGBA, encoded frames are BGRA.
                    pix[d] = src[s + 2];
                    pix[d + 1] = src[s + 1];
                    pix[d + 2] = src[s];
                    pix[d + 3] = 255;
                } else {
                    let inv = 255 - a;
                    pix[d] = ((src[s + 2] as u32 * a + pix[d] as u32 * inv) / 255) as u8;
                    pix[d + 1] = ((src[s + 1] as u32 * a + pix[d + 1] as u32 * inv) / 255) as u8;
                    pix[d + 2] = ((src[s] as u32 * a + pix[d + 2] as u32 * inv) / 255) as u8;
                    pix[d + 3] = 255;
                }
            }
        }
    }
}

fn alpha_bbox(img: &RgbaImage) -> Option<(u32, u32, u32, u32)> {
    let (w, h) = img.dimensions();
    let raw = img.as_raw();
    let (mut x0, mut y0, mut x1, mut y1) = (w, h, 0, 0);
    for y in 0..h {
        let row = y as usize * w as usize * 4;
        for x in 0..w {
            if raw[row + x as usize * 4 + 3] != 0 {
                x0 = x0.min(x);
                y0 = y0.min(y);
                x1 = x1.max(x + 1);
                y1 = y1.max(y + 1);
            }
        }
    }
    (x1 > x0 && y1 > y0).then_some((x0, y0, x1, y1))
}

#[cfg(test)]
mod tests {
    use super::*;
    use image::Rgba;

    #[test]
    fn blends_alpha_and_limits_to_the_bounding_box() {
        let dir = std::env::temp_dir().join("winpaste-annot-test");
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("layer.png");
        let mut img = RgbaImage::new(4, 4);
        img.put_pixel(1, 1, Rgba([255, 0, 0, 255]));
        img.put_pixel(2, 1, Rgba([0, 0, 255, 128]));
        img.save(&path).unwrap();

        let mut layer = AnnotLayer::default();
        layer.set(path.clone(), 1);
        let mut frame = vec![0u8; 4 * 4 * 4];
        layer.composite(&mut frame, 4, 4);
        // Opaque red at (1,1), BGRA order.
        let o = (1 * 4 + 1) * 4;
        assert_eq!(&frame[o..o + 3], &[0, 0, 255]);
        // 50% blue over black -> ~127 blue.
        let o = (1 * 4 + 2) * 4;
        assert!((126..=129).contains(&frame[o]));
        assert_eq!(&frame[o + 1..o + 3], &[0, 0]);
        // Outside the bbox stays untouched.
        let o = (3 * 4 + 3) * 4;
        assert_eq!(&frame[o..o + 4], &[0, 0, 0, 0]);
        let _ = std::fs::remove_file(&path);
    }
}
