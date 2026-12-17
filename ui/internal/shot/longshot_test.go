//go:build !noscreencapture

package shot

import (
	"image"
	"image/color"
	"testing"
)

func noiseImage(w, h int, seed uint32) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	v := seed
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v = v*1664525 + 1013904223
			img.SetRGBA(x, y, colorRGBA(uint8(v>>24), uint8(v>>16), uint8(v>>8)))
		}
	}
	return img
}

func colorRGBA(r, g, b uint8) color.RGBA {
	return color.RGBA{R: r, G: g, B: b, A: 255}
}

func TestStitcherAppendsScrollFrame(t *testing.T) {
	base := noiseImage(96, 240, 7)
	frame := image.NewRGBA(image.Rect(0, 0, 96, 240))
	copyRGBA(frame, image.Pt(0, 0), base, image.Rect(0, 40, 96, 240))
	more := noiseImage(96, 40, 99)
	copyRGBA(frame, image.Pt(0, 200), more, more.Bounds())

	s := newStitcher(base, false)
	status, dy := s.Add(frame)
	if status != StitchOK || dy != 40 {
		t.Fatalf("status=%v dy=%d, want ok/40", status, dy)
	}
	if got := s.Height(); got != 280 {
		t.Fatalf("canvas height=%d, want 280", got)
	}
}

func TestStitcherStaticAndGarbage(t *testing.T) {
	base := noiseImage(64, 160, 3)
	s := newStitcher(base, false)
	if status, _ := s.Add(cloneRGBA(base)); status != StitchStatic {
		t.Fatalf("identical frame status=%v, want static", status)
	}
	other := noiseImage(64, 160, 12345)
	if status, _ := s.Add(other); status == StitchOK {
		t.Fatal("unrelated frame must not stitch")
	}
}

func TestStitchHeightLimitFollowsMemoryBudget(t *testing.T) {
	if got, want := stitchHeightLimit(2560), stitchMaxBytes/4/2560; got != want {
		t.Fatalf("limit at 2560 px=%d, want %d", got, want)
	}
	if got := stitchHeightLimit(8); got != stitchMaxHeight {
		t.Fatalf("limit at 8 px=%d, want the row cap %d", got, stitchMaxHeight)
	}
	if got := stitchHeightLimit(0); got != stitchMaxHeight {
		t.Fatalf("limit at 0 px=%d, want the row cap %d", got, stitchMaxHeight)
	}
}

func TestStitcherStopsAtLimit(t *testing.T) {
	base := noiseImage(96, 240, 7)
	frame := image.NewRGBA(image.Rect(0, 0, 96, 240))
	copyRGBA(frame, image.Pt(0, 0), base, image.Rect(0, 40, 96, 240))
	more := noiseImage(96, 40, 99)
	copyRGBA(frame, image.Pt(0, 200), more, more.Bounds())

	s := newStitcher(base, false)
	s.maxH = 279 // the next frame would make it 280 rows
	if status, _ := s.Add(frame); status != StitchLimit {
		t.Fatalf("status=%v, want limit", status)
	}
	if got := s.Height(); got != 240 {
		t.Fatalf("canvas height=%d, want the unchanged 240", got)
	}
}

func TestStitcherHorizontalRotatesBack(t *testing.T) {
	wide := noiseImage(240, 80, 11)
	s := newStitcher(wide, true)
	// In rotated space the "scroll" is vertical by 30 px.
	rot := rotate90(wide)
	frame := image.NewRGBA(rot.Bounds())
	copyRGBA(frame, image.Pt(0, 0), rot, image.Rect(0, 30, 80, 240))
	more := rotate90(noiseImage(30, 80, 5))
	copyRGBA(frame, image.Pt(0, 210), more, image.Rect(0, 0, 80, 30))
	if status, _ := s.Add(rotate270(frame)); status != StitchOK {
		t.Fatalf("horizontal stitch status=%v", status)
	}
	out := s.Canvas()
	if out.Bounds().Dx() != 270 || out.Bounds().Dy() != 80 {
		t.Fatalf("canvas=%v, want 270x80", out.Bounds())
	}
}

func TestDetectContoursFindsButton(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 240, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 240; x++ {
			img.SetRGBA(x, y, colorRGBA(30, 30, 30))
		}
	}
	for x := 60; x < 160; x++ {
		img.SetRGBA(x, 80, colorRGBA(240, 240, 240))
		img.SetRGBA(x, 120, colorRGBA(240, 240, 240))
	}
	for y := 80; y <= 120; y++ {
		img.SetRGBA(60, y, colorRGBA(240, 240, 240))
		img.SetRGBA(160, y, colorRGBA(240, 240, 240))
	}
	boxes := detectContours(img)
	found := false
	for _, b := range boxes {
		if absInt(b.Phys.Min.X-60) <= 14 && absInt(b.Phys.Min.Y-80) <= 14 &&
			absInt(b.Phys.Dx()-100) <= 16 && absInt(b.Phys.Dy()-40) <= 16 {
			found = true
		}
	}
	if !found {
		t.Fatalf("button contour not found: %+v", boxes)
	}
}

func TestSnapPrefersWindowThenContourThenChild(t *testing.T) {
	targets := []snapTarget{
		{HWND: 1, Rect: rectF{X: 0, Y: 0, W: 300, H: 200}, Phys: image.Rect(0, 0, 300, 200), Area: 60000},
		{HWND: 1, Parent: 1, Element: true, Contour: true,
			Rect: rectF{X: 20, Y: 20, W: 80, H: 40}, Phys: image.Rect(20, 20, 100, 60), Area: 3200},
		{HWND: 1, Parent: 1, Element: true,
			Rect: rectF{X: 30, Y: 30, W: 20, H: 20}, Phys: image.Rect(30, 30, 50, 50), Area: 400},
	}
	if got := pickSnapTarget(targets, 40, 40); got != 0 {
		t.Fatalf("hover picked %d, want top-level window", got)
	}
	list := targetsUnderPoint(targets, 40, 40)
	if len(list) != 3 || list[0] != 0 || list[1] != 1 || list[2] != 2 {
		t.Fatalf("Tab order=%v, want [window contour child]", list)
	}
	if got := nextUnderPoint(targets, 1, 40, 40); got != 2 {
		t.Fatalf("next after contour=%d, want child", got)
	}
}

func TestSnapUsesTopmostWindowNotSmallest(t *testing.T) {
	// A large topmost window overlaps a smaller window behind it. Hovering the
	// overlap must keep the topmost window, not the smaller background one.
	targets := []snapTarget{
		{HWND: 1, Z: 0, Rect: rectF{X: 0, Y: 0, W: 300, H: 200}, Phys: image.Rect(0, 0, 300, 200), Area: 60000},
		{HWND: 1, Parent: 1, Z: 0, Element: true,
			Rect: rectF{X: 50, Y: 50, W: 80, H: 40}, Phys: image.Rect(50, 50, 130, 90), Area: 3200},
		{HWND: 2, Z: 1, Rect: rectF{X: 40, Y: 40, W: 80, H: 80}, Phys: image.Rect(40, 40, 120, 120), Area: 6400},
		{HWND: 2, Parent: 2, Z: 1, Element: true,
			Rect: rectF{X: 55, Y: 55, W: 10, H: 10}, Phys: image.Rect(55, 55, 65, 65), Area: 100},
	}
	if got := pickSnapTarget(targets, 60, 60); got != 0 {
		t.Fatalf("hover picked %d, want topmost window 0", got)
	}
	if got := pickAnyTarget(targets, 60, 60); got != 1 {
		t.Fatalf("right-click picked %d, want element of topmost window", got)
	}
	if got := pickSnapTarget(targets, -5, -5); got != -1 {
		t.Fatalf("hover outside picked %d, want none", got)
	}
}

// Hover must land on the control inside a window, not stop at the window.
func TestHoverPicksElementUnderCursor(t *testing.T) {
	win := snapTarget{
		HWND: 10, Z: 0, AppName: "Chrome",
		Rect: rectF{X: 100, Y: 100, W: 600, H: 400},
		Phys: image.Rect(100, 100, 700, 500),
		Area: 600 * 400,
	}
	btn := snapTarget{
		HWND: 10, Parent: 10, Z: 0, AppName: "Chrome", Title: "保存",
		Class: "按钮", Element: true, UIA: true,
		Rect: rectF{X: 200, Y: 120, W: 90, H: 30},
		Phys: image.Rect(200, 120, 290, 150),
		Area: 90 * 30,
	}
	targets := []snapTarget{win, btn}
	if idx := pickHoverTarget(targets, 220, 130); idx != 1 {
		t.Fatalf("hover inside control = %d, want 1", idx)
	}
	if idx := pickHoverTarget(targets, 600, 400); idx != 0 {
		t.Fatalf("hover outside control = %d, want window 0", idx)
	}
}

func TestPhysToDipHandlesNegativeMonitor(t *testing.T) {
	got := physToDip(image.Rect(-1920, -200, -960, 880),
		image.Rect(-1920, -200, 0, 880), 1.5)
	if got.X != 0 || got.Y != 0 || got.W != 640 || got.H != 720 {
		t.Fatalf("rect=%+v, want 640x720 at origin", got)
	}
	if !nearRect(image.Rect(0, 0, 100, 100), image.Rect(2, -1, 101, 102), 3) {
		t.Fatal("nearRect should tolerate DWM shadow differences")
	}
}
