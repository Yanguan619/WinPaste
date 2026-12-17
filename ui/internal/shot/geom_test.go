//go:build !noscreencapture

package shot

import (
	"image"
	"image/color"
	"testing"
)

func TestNormalizeClampAndToolbar(t *testing.T) {
	r := normalize(100, 90, 20, 30)
	if r != (rectF{X: 20, Y: 30, W: 80, H: 60}) {
		t.Fatalf("normalize = %+v", r)
	}
	r = clampRect(rectF{X: -5, Y: -6, W: 40, H: 50}, 20, 30)
	if r != (rectF{X: 0, Y: 0, W: 20, H: 30}) {
		t.Fatalf("clamp = %+v", r)
	}
	x, y := toolbarPos(rectF{X: 500, Y: 10, W: 100, H: 100}, 800, 600, 160, 32)
	if x != 440 || y != 118 {
		t.Fatalf("toolbar = %v,%v", x, y)
	}
}

func TestCropAndDIB(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 3, 2))
	src.Set(1, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	out := cropRGBA(src, image.Rect(1, 0, 3, 2))
	if out.Bounds().Dx() != 2 || out.Bounds().Dy() != 2 {
		t.Fatalf("crop size = %v", out.Bounds())
	}
	if got := out.RGBAAt(0, 0); got.R != 10 || got.G != 20 || got.B != 30 {
		t.Fatalf("crop pixel = %+v", got)
	}
	raw := dibBytes(out)
	if len(raw) != 40+2*2*4 {
		t.Fatalf("dib len = %d", len(raw))
	}
	if raw[0] != 40 || raw[4] != 2 || raw[9] != 0 {
		t.Fatalf("dib header = %v", raw[:12])
	}
}
