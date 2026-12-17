//go:build !noscreencapture

package shot

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestOverlayHoverAndDrag(t *testing.T) {
	o, test := newTestOverlay(800, 600)
	o.targets = []snapTarget{{
		AppName: "记事本",
		Title:   "无标题 - 记事本",
		Rect:    rectF{X: 100, Y: 100, W: 300, H: 200},
		Phys:    image.Rect(100, 100, 400, 300),
	}}
	test.MoveTo(ui.Point{X: 150, Y: 150})
	if o.targetIdx != 0 {
		t.Fatalf("hover target = %d, want 0", o.targetIdx)
	}
	test.MoveTo(ui.Point{X: 600, Y: 500})
	if o.targetIdx != -1 {
		t.Fatalf("hover outside target = %d, want -1", o.targetIdx)
	}

	test.Drag(ui.Point{X: 100, Y: 90}, ui.Point{X: 300, Y: 240})
	test.Frame()
	if !o.hasSel.Peek() {
		t.Fatal("drag did not create a selection")
	}
	if o.sel.X != 100 || o.sel.Y != 90 || o.sel.W != 200 || o.sel.H != 150 {
		t.Fatalf("selection = %+v", o.sel)
	}
}
