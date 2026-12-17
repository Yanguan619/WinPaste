//go:build !noscreencapture

package rec

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// The live canvas sits over the recorded area. It must stay click-through
// for the mouse without tinting the video: alpha 1/255, never 1 (opaque),
// which blacked out the whole recording.
func TestCanvasBackgroundIsAlmostTransparent(t *testing.T) {
	a := &annotSession{
		rect:   image.Rect(0, 0, 200, 120),
		tool:   annArrow,
		ink:    color.RGBA{255, 0, 0, 255},
		width:  4,
		number: 1,
	}
	test := ui.NewTester(a.canvasView, 200, 120)
	test.Frame()
	img := test.Image()
	if img == nil {
		t.Fatal("canvas rendered no image")
	}
	if got := img.RGBAAt(10, 10).A; got == 0 || got > 2 {
		t.Fatalf("canvas background alpha = %d, want 1..2", got)
	}
}

func TestRenderAnnotPNGDrawsMarksTransparently(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "layer.png")
	marks := []recMark{
		{kind: annRect, pts: []image.Point{{20, 20}, {120, 90}}, ink: color.RGBA{255, 0, 0, 255}, width: 4},
		{kind: annArrow, pts: []image.Point{{200, 40}, {320, 120}}, ink: color.RGBA{0, 255, 0, 255}, width: 4},
		{kind: annNumber, pts: []image.Point{{80, 200}}, ink: color.RGBA{0, 0, 255, 255}, width: 4, num: 7},
	}
	if err := renderAnnotPNG(path, 400, 300, marks); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 400 || b.Dy() != 300 {
		t.Fatalf("size = %v", b)
	}
	if _, _, _, a := img.At(5, 5).RGBA(); a != 0 {
		t.Fatalf("background alpha = %d, want 0", a)
	}
	// The rectangle's top edge and the number badge must be opaque.
	if _, _, _, a := img.At(60, 20).RGBA(); a == 0 {
		t.Fatal("rectangle edge is transparent")
	}
	if _, _, _, a := img.At(80, 200).RGBA(); a == 0 {
		t.Fatal("number badge is transparent")
	}
}
