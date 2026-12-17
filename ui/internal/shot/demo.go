//go:build !noscreencapture

package shot

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"

	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
)

// RenderDemo paints the screenshot overlay offscreen with a synthetic desktop
// and a few annotations. It is the visual check for the toolbar, selection
// chrome and info bar without touching the live screen or the engine.
func RenderDemo(path string) error {
	const w, h = 1280, 800
	sc := &screenShot{img: demoScreen(w, h), phys: image.Rect(0, 0, w, h)}
	o := &overlay{
		mgr:        New(func(proto.Msg) error { return nil }),
		src:        sc.img,
		bmp:        ui.NewBitmap(sc.img),
		phys:       sc.phys,
		dipW:       w,
		dipH:       h,
		hasSel:     ui.NewSignal(true),
		toolX:      ui.NewSignal(float32(180)),
		toolY:      ui.NewSignal(float32(640)),
		toolSig:    ui.NewSignal(toolRect),
		editOn:     ui.NewSignal(false),
		editVal:    ui.NewSignal(""),
		nextNumber: 4,
		selAnnot:   -1,
		sel:        rectF{X: 180, Y: 150, W: 720, H: 450},
	}
	o.annots = []annotation{
		{kind: toolRect, a: ui.Point{X: 260, Y: 230}, b: ui.Point{X: 520, Y: 330}},
		{kind: toolArrow, a: ui.Point{X: 560, Y: 400}, b: ui.Point{X: 760, Y: 300}},
		{kind: toolNumber, a: ui.Point{X: 600, Y: 220}, number: 1},
		{kind: toolText, a: ui.Point{X: 270, Y: 350}, text: "示例标注"},
	}
	o.ensureUI()
	o.sizeW.Set("720")
	o.sizeH.Set("450")
	o.syncSelection()
	test := ui.NewTester(o.view, float32(w), float32(h))
	test.Frame()
	img := test.Image()
	if img == nil {
		return fmt.Errorf("offscreen render produced no image")
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

func demoScreen(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			t := float64(y) / float64(h)
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(26 + 24*t),
				G: uint8(34 + 30*t),
				B: uint8(48 + 40*t),
				A: 255,
			})
		}
	}
	paper := color.RGBA{246, 247, 250, 255}
	line := color.RGBA{208, 212, 220, 255}
	accent := color.RGBA{58, 120, 220, 255}
	fillRect(img, image.Rect(120, 80, 1160, 720), paper)
	fillRect(img, image.Rect(120, 80, 1160, 136), color.RGBA{232, 235, 242, 255})
	for i := 0; i < 3; i++ {
		fillRect(img, image.Rect(152+i*22, 96, 160+i*22, 120), []color.RGBA{
			{235, 96, 92, 255}, {240, 190, 80, 255}, {90, 190, 120, 255},
		}[i])
	}
	for i := 0; i < 7; i++ {
		y := 190 + i*54
		fillRect(img, image.Rect(180, y, 180+120+i*30, y+14), line)
		fillRect(img, image.Rect(180, y+22, 180+540-i*18, y+30), line)
	}
	fillRect(img, image.Rect(840, 190, 1100, 420), color.RGBA{226, 236, 252, 255})
	fillRect(img, image.Rect(860, 210, 1080, 250), accent)
	fillRect(img, image.Rect(860, 270, 1020, 282), line)
	fillRect(img, image.Rect(860, 296, 1060, 308), line)
	return img
}

func fillRect(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	r = r.Intersect(img.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}
