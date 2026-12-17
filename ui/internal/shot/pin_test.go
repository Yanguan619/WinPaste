//go:build !noscreencapture

package shot

import (
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
)

func redPixels(img *image.RGBA) int {
	var count int
	for y := 0; y < img.Rect.Dy(); y++ {
		for x := 0; x < img.Rect.Dx(); x++ {
			c := img.RGBAAt(x, y)
			if c.R > 170 && c.G < 140 && c.B < 140 {
				count++
			}
		}
	}
	return count
}

// Annotation now happens inside the pin: a drag on the pin canvas commits
// marks straight into the same bitmap, without a screenshot overlay window.
func TestPinAnnotatesInPlace(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 160, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 160; x++ {
			img.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
		}
	}
	p := &pinWindow{
		mgr:  New(func(proto.Msg) error { return nil }),
		img:  img,
		bmp:  ui.NewBitmap(img),
		phys: image.Rect(0, 0, 160, 100),
		zoom: 1,
	}
	p.ensureSignals()
	p.beginAnnot()
	if !p.annotating {
		t.Fatal("pin did not enter annotation mode")
	}
	pad := p.padDIP()
	p.annotPointer(ui.PointerEvent{Kind: ui.PointerPress, Button: 0, Clicks: 1,
		X: pad + 10, Y: pad + 10})
	p.annotPointer(ui.PointerEvent{Kind: ui.PointerMove, X: pad + 90, Y: pad + 70})
	p.annotPointer(ui.PointerEvent{Kind: ui.PointerRelease})
	if len(p.annotAnnots) != 1 {
		t.Fatalf("annotations = %d, want 1", len(p.annotAnnots))
	}
	p.finishAnnot(true)
	if p.annotating {
		t.Fatal("pin stayed in annotation mode")
	}
	if redPixels(p.img) == 0 {
		t.Fatal("marks were not baked into the pin bitmap")
	}
}
