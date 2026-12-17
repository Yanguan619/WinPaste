//go:build !noscreencapture

package shot

import (
	"image"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
)

func solidShot(w, h int) *screenShot {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i+0] = 40
		img.Pix[i+1] = 50
		img.Pix[i+2] = 60
		img.Pix[i+3] = 255
	}
	return &screenShot{img: img, phys: image.Rect(0, 0, w, h)}
}

func newTestOverlay(w, h int) (*overlay, *ui.Tester) {
	sc := solidShot(w, h)
	o := &overlay{
		mgr:        New(func(proto.Msg) error { return nil }),
		src:        sc.img,
		bmp:        ui.NewBitmap(sc.img),
		phys:       sc.phys,
		dipW:       float32(w),
		dipH:       float32(h),
		hasSel:     ui.NewSignal(false),
		toolX:      ui.NewSignal(float32(0)),
		toolY:      ui.NewSignal(float32(0)),
		toolSig:    ui.NewSignal(toolRect),
		editOn:     ui.NewSignal(false),
		editVal:    ui.NewSignal(""),
		nextNumber: 1,
		selAnnot:   -1,
	}
	test := ui.NewTester(o.view, float32(w), float32(h))
	return o, test
}

func TestExportRectAtDifferentDPIs(t *testing.T) {
	for _, scale := range []float32{1, 1.25, 1.5, 2} {
		w := int(200 * scale)
		h := int(100 * scale)
		o, _ := newTestOverlay(w, h)
		o.dipW, o.dipH = 200, 100
		o.sel = rectF{X: 20, Y: 10, W: 100, H: 50}
		o.annots = []annotation{{
			kind: toolRect,
			a:    ui.Point{X: 30, Y: 20},
			b:    ui.Point{X: 80, Y: 60},
		}}
		_, out := o.renderSelection()
		if out == nil {
			t.Fatalf("scale %v: no image", scale)
		}
		x := int(10 * scale)
		y := int(10 * scale)
		found := false
		for dy := -2; dy <= 2 && !found; dy++ {
			for dx := -2; dx <= 2; dx++ {
				if x+dx < 0 || y+dy < 0 || x+dx >= out.Rect.Dx() || y+dy >= out.Rect.Dy() {
					continue
				}
				c := out.RGBAAt(x+dx, y+dy)
				if c.R > 170 && c.G < 140 && c.B < 140 {
					found = true
					break
				}
			}
		}
		if !found {
			t.Fatalf("scale %v: no red edge at %d,%d", scale, x, y)
		}
	}
}

func TestMosaicWordClickSyncsSameText(t *testing.T) {
	o, _ := newTestOverlay(400, 200)
	o.sel = rectF{X: 0, Y: 0, W: 400, H: 200}
	o.ocrSel = o.sel
	o.ocrWords = []proto.OcrWord{
		{Text: "张三", X: 40, Y: 30, W: 24, H: 12},
		{Text: "张三", X: 200, Y: 80, W: 24, H: 12},
	}
	if !o.addMosaicAt(ui.Point{X: 45, Y: 35}) {
		t.Fatal("click did not hit an OCR word")
	}
	if len(o.annots) != 2 {
		t.Fatalf("mosaic marks = %d, want 2", len(o.annots))
	}
	for _, a := range o.annots {
		if a.kind != toolMosaic {
			t.Fatalf("mark kind = %v, want mosaic", a.kind)
		}
	}
}

func TestUndoRedoAndMoveSelection(t *testing.T) {
	o, _ := newTestOverlay(400, 200)
	o.sel = rectF{X: 50, Y: 40, W: 100, H: 80}
	o.hasSel.Set(true)
	o.pushUndo()
	o.annots = append(o.annots, annotation{
		kind: toolRect,
		a:    ui.Point{X: 60, Y: 50},
		b:    ui.Point{X: 90, Y: 80},
	})
	if len(o.annots) != 1 {
		t.Fatal("annotation not added")
	}
	o.undoLast()
	if len(o.annots) != 0 {
		t.Fatal("undo did not remove annotation")
	}
	o.redoLast()
	if len(o.annots) != 1 {
		t.Fatal("redo did not restore annotation")
	}

	o.toolSig.Set(toolMove)
	o.startPointer(60, 50)
	o.movePointer(80, 70)
	o.endPointer(false)
	if o.sel.X != 70 || o.sel.Y != 60 {
		t.Fatalf("selection = %+v", o.sel)
	}
	if o.annots[0].a.X != 80 || o.annots[0].a.Y != 70 {
		t.Fatalf("annotation = %+v", o.annots[0])
	}
}

func TestTextToolCommitsThroughInput(t *testing.T) {
	o, _ := newTestOverlay(400, 200)
	o.sel = rectF{X: 20, Y: 10, W: 300, H: 150}
	o.hasSel.Set(true)
	o.setTool(toolText)
	o.beginText(ui.Point{X: 40, Y: 30})
	if !o.editOn.Peek() {
		t.Fatal("text input did not open")
	}
	o.editVal.Set("中文 label")
	o.commitText()
	if o.editOn.Peek() {
		t.Fatal("text input stayed open")
	}
	if len(o.annots) != 1 || o.annots[0].text != "中文 label" {
		t.Fatalf("annotations = %+v", o.annots)
	}
}

func TestAnnotationHitAndRenumber(t *testing.T) {
	annots := []annotation{
		{kind: toolNumber, a: ui.Point{X: 10, Y: 10}, number: 1},
		{kind: toolRect, a: ui.Point{X: 40, Y: 20}, b: ui.Point{X: 90, Y: 60}},
		{kind: toolNumber, a: ui.Point{X: 120, Y: 20}, number: 2},
	}
	if idx := hitAnnotationIndex(annots, ui.Point{X: 60, Y: 40}); idx != 1 {
		t.Fatalf("hit=%d, want rectangle", idx)
	}
	if idx := hitAnnotationIndex(annots, ui.Point{X: 200, Y: 200}); idx != -1 {
		t.Fatalf("hit=%d, want none", idx)
	}
	annots = append(annots[:0], annots[0], annots[2])
	if next := renumber(annots); next != 3 || annots[1].number != 2 {
		t.Fatalf("renumber next=%d numbers=%d,%d", next, annots[0].number, annots[1].number)
	}
}

func TestEscapeCancelsDraftBeforeClosing(t *testing.T) {
	o, _ := newTestOverlay(400, 200)
	o.sel = rectF{X: 20, Y: 10, W: 300, H: 150}
	o.hasSel.Set(true)
	o.draft = &annotation{kind: toolRect, a: ui.Point{X: 40, Y: 30}, b: ui.Point{X: 80, Y: 60}}
	if !o.key(ui.KeyEvent{Key: ui.KeyEscape}) {
		t.Fatal("escape not handled")
	}
	if o.draft != nil {
		t.Fatal("draft not cancelled")
	}
	if o.closed {
		t.Fatal("overlay closed before the draft was cancelled")
	}
}
