//! Cursor-following crop for recordings (the old Go camera, ported).
//!
//! A fixed zoom keeps the encoded frame size constant while the crop pans, so
//! the encoder never has to be reconfigured mid-recording. The zoom is 1.5x
//! unless the selection is bigger than the 1080p encoding cap, in which case
//! it is raised just enough for the crop to fit: the encoded frame is then
//! always captured 1:1, with no rescaling and no blur.

use std::time::Duration;

const RECORD_ZOOM: f64 = 1.5;
/// Encoded frame cap (1920x1080), the same budget the output size cap used.
const MAX_W: f64 = 1920.0;
const MAX_H: f64 = 1080.0;

fn even(v: i32) -> i32 {
    if v < 2 {
        2
    } else {
        v - v % 2
    }
}

fn clamp_f(v: f64, lo: f64, hi: f64) -> f64 {
    v.max(lo).min(hi)
}

pub struct Camera {
    src_w: f64,
    src_h: f64,
    crop_w: i32,
    crop_h: i32,
    x: f64,
    y: f64,
    tx: f64,
    ty: f64,
    started: bool,
}

impl Camera {
    pub fn new(w: i32, h: i32) -> Option<Self> {
        if w <= 0 || h <= 0 {
            return None;
        }
        let mut zoom = RECORD_ZOOM;
        zoom = zoom.max(w as f64 / MAX_W).max(h as f64 / MAX_H);
        let cw = even((w as f64 / zoom).round() as i32);
        let ch = even((h as f64 / zoom).round() as i32);
        if cw < 320 || ch < 180 || cw >= w || ch >= h {
            return None;
        }
        Some(Self {
            src_w: w as f64,
            src_h: h as f64,
            crop_w: cw,
            crop_h: ch,
            x: w as f64 / 2.0,
            y: h as f64 / 2.0,
            tx: w as f64 / 2.0,
            ty: h as f64 / 2.0,
            started: false,
        })
    }

    pub fn crop_size(&self) -> (i32, i32) {
        (self.crop_w, self.crop_h)
    }

    /// `cx`/`cy` are cursor positions inside the selected rectangle, in the
    /// rectangle's own pixel coordinates. A cursor outside it leaves the last
    /// target alone, so moving to another monitor does not snap the view.
    pub fn update(&mut self, cx: i32, cy: i32, dt: Duration) {
        let half_w = self.crop_w as f64 / 2.0;
        let half_h = self.crop_h as f64 / 2.0;
        let fx = cx as f64;
        let fy = cy as f64;
        if fx >= 0.0 && fx <= self.src_w && fy >= 0.0 && fy <= self.src_h {
            self.tx = clamp_f(fx, half_w, self.src_w - half_w);
            self.ty = clamp_f(fy, half_h, self.src_h - half_h);
        }
        if !self.started {
            self.x = self.tx;
            self.y = self.ty;
            self.started = true;
            return;
        }
        let mut dt = dt.as_secs_f64();
        if dt <= 0.0 {
            dt = 1.0 / 60.0;
        }
        dt = dt.min(0.1);
        let alpha = 1.0 - (-dt / 0.22).exp();
        self.x += (self.tx - self.x) * alpha;
        self.y += (self.ty - self.y) * alpha;
        if (self.tx - self.x).abs() < 0.01 {
            self.x = self.tx;
        }
        if (self.ty - self.y).abs() < 0.01 {
            self.y = self.ty;
        }
        self.x = clamp_f(self.x, half_w, self.src_w - half_w);
        self.y = clamp_f(self.y, half_h, self.src_h - half_h);
    }

    /// Crop window inside the selected rectangle, in its pixel coordinates.
    pub fn rect(&self) -> (i32, i32, i32, i32) {
        let mut x = (self.x - self.crop_w as f64 / 2.0).round() as i32;
        let mut y = (self.y - self.crop_h as f64 / 2.0).round() as i32;
        x = x.clamp(0, (self.src_w as i32 - self.crop_w).max(0));
        y = y.clamp(0, (self.src_h as i32 - self.crop_h).max(0));
        (x, y, self.crop_w, self.crop_h)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn clamps_to_source() {
        let mut c = Camera::new(1920, 1080).expect("camera");
        assert_eq!(c.crop_size(), (1280, 720));
        c.update(0, 0, Duration::from_secs(1));
        for _ in 0..120 {
            c.update(0, 0, Duration::from_secs_f64(1.0 / 30.0));
        }
        assert_eq!(c.rect(), (0, 0, 1280, 720));
        for _ in 0..240 {
            c.update(1920, 1080, Duration::from_secs_f64(1.0 / 30.0));
        }
        assert_eq!(c.rect(), (640, 360, 1280, 720));
    }

    #[test]
    fn small_selections_have_no_camera() {
        assert!(Camera::new(320, 180).is_none());
    }

    #[test]
    fn large_selections_still_fit_1080p() {
        let c = Camera::new(3840, 2160).expect("camera");
        assert_eq!(c.crop_size(), (1920, 1080));
        let c = Camera::new(2560, 1600).expect("camera");
        assert_eq!(c.crop_size(), (1706, 1066));
    }
}
