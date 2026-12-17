//go:build !noscreencapture

package rec

import (
	"image"
	"image/color"
	"log"
	"math"
	"strconv"
	"sync"

	"github.com/egoist/mygo"
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
	"github.com/winpaste/ui/internal/uibg"
	"github.com/winpaste/ui/internal/uimotion"
)

// Live annotation tools. The video only needs the four marks below; the full
// thirteen-tool set lives in the screenshot editor.
const (
	annArrow = iota
	annRect
	annNumber
	annPen
)

type recMark struct {
	kind  int
	pts   []image.Point
	ink   color.RGBA
	width int
	num   int
}

func (m recMark) clone() recMark {
	out := m
	out.pts = append([]image.Point(nil), m.pts...)
	return out
}

// annotSession is a transparent canvas over the recorded rectangle plus a
// separate palette window. The palette is excluded from capture; the canvas
// is deliberately not, so DXGI desktop duplication records the marks. Window
// (WGC) recordings get the same marks through the engine's annotation layer.
type annotSession struct {
	mgr  *Manager
	sess *session
	rect image.Rectangle
	path string

	mu      sync.Mutex
	marks   []recMark
	draft   *recMark
	version uint64
	tool    int
	ink     color.RGBA
	width   int
	number  int

	canvas *mygo.Window
	pal    *mygo.Window

	toolSig   [4]*ui.Signal[bool]
	inkSig    [4]*ui.Signal[bool]
	through   *ui.Signal[bool]
	rendering bool
	dirty     bool
	closed    bool

	canvasBG bool
	palBG    bool
}

var annotPalette = []color.RGBA{
	{235, 64, 64, 255},
	{255, 196, 0, 255},
	{52, 199, 89, 255},
	{64, 156, 255, 255},
}

func newAnnotSession(m *Manager, s *session, rect image.Rectangle) *annotSession {
	a := &annotSession{
		mgr:    m,
		sess:   s,
		rect:   rect,
		tool:   annArrow,
		ink:    annotPalette[0],
		width:  4,
		number: 1,
		path:   annotTempPath(),
	}
	for i := range a.toolSig {
		a.toolSig[i] = ui.NewSignal(i == annArrow)
	}
	for i := range a.inkSig {
		a.inkSig[i] = ui.NewSignal(i == 0)
	}
	a.through = ui.NewSignal(false)
	return a
}

func (a *annotSession) show() {
	if a.canvas != nil || a.closed {
		return
	}
	a.canvas = mygo.NewWindow(mygo.WindowOptions{
		Title:           "WinPaste 标注",
		Width:           a.rect.Dx(),
		Height:          a.rect.Dy(),
		Hidden:          true,
		Frameless:       true,
		Transparent:     true,
		Panel:           true,
		AlwaysOnTop:     true,
		SkipTaskbar:     true,
		DisableResize:   true,
		DisableMove:     true,
		DisableMinimize: true,
		DisableMaximize: true,
		DisableShadow:   true,
		CornerRadius:    0,
		Content:         ui.View(a.canvasView),
	})
	setWindowPhysical(a.canvas.NativeHandle(), a.rect)
	a.canvas.ShowInactive()
	a.showPalette()
	a.repaint()
}

func (a *annotSession) showPalette() {
	if a.pal != nil {
		return
	}
	bar := a.sess
	x, y := bar.barX, bar.barY+BarHeight+8
	// Keep the palette out of the captured rectangle: WDA_EXCLUDEFROMCAPTURE
	// is not honoured by every capture path, so geometry is the reliable part.
	if y < a.rect.Max.Y && y+annotPaletteH > a.rect.Min.Y {
		y = bar.barY - annotPaletteH - 8
	}
	if work := workAreaAt(a.rect.Min); !work.Empty() {
		if y < work.Min.Y {
			y = work.Min.Y + 8
			if a.rect.Max.X+annotPaletteW+8 <= work.Max.X {
				x = a.rect.Max.X + 8
			} else if a.rect.Min.X-annotPaletteW-8 >= work.Min.X {
				x = a.rect.Min.X - annotPaletteW - 8
			}
		}
		x = min(max(x, work.Min.X+8), work.Max.X-annotPaletteW-8)
		y = min(max(y, work.Min.Y+8), work.Max.Y-annotPaletteH-8)
	}
	a.pal = mygo.NewWindow(mygo.WindowOptions{
		Title:           "WinPaste 标注工具",
		Width:           annotPaletteW,
		Height:          annotPaletteH,
		X:               x,
		Y:               y,
		Hidden:          true,
		Frameless:       true,
		Transparent:     true,
		Panel:           true,
		AlwaysOnTop:     true,
		SkipTaskbar:     true,
		DisableFocus:    true,
		DisableResize:   true,
		DisableMove:     true,
		DisableMinimize: true,
		DisableMaximize: true,
		DisableShadow:   true,
		CornerRadius:    8,
		Content:         ui.View(a.paletteView),
	})
	excludeFromCapture(a.pal.NativeHandle())
	a.pal.ShowInactive()
}

func (a *annotSession) canvasView() {
	if !a.canvasBG {
		a.canvasBG = true
		uibg.Clear()
	}
	root := ui.Box().
		Style(sty.Width(sty.Fill), sty.Height(sty.Fill),
			sty.Cursor(sty.CursorCrosshair)).
		Focusable().
		OnKey(a.onKey).
		OnPointer(a.pointer)
	root.Draw(func(p *ui.Painter, r ui.Rect) { a.draw(p) })
}

func (a *annotSession) paletteView() {
	if !a.palBG {
		a.palBG = true
		uibg.Clear()
	}
	row := ui.Row().
		Style(sty.Width(sty.Fill), sty.Height(sty.Fill),
			sty.PaddingX(6), sty.Gap(4), sty.Align(sty.Center),
			sty.Radius(8), sty.Background(sty.RGB(28, 28, 32)),
			sty.BorderWidth(1), sty.BorderColor(sty.RGB(70, 70, 78)))
	row.Children(func() {
		a.palTool(annArrow, "箭头")
		a.palTool(annRect, "方框")
		a.palTool(annNumber, "序号")
		a.palTool(annPen, "画笔")
		ui.Box().Style(sty.Width(1), sty.Height(18), sty.Background(sty.RGB(70, 70, 78)))
		for i := range annotPalette {
			a.palColor(i)
		}
		ui.Box().Style(sty.Width(1), sty.Height(18), sty.Background(sty.RGB(70, 70, 78)))
		a.palButton("撤销", a.undo)
		a.palButton("清空", a.clear)
		ui.Show(a.through, func() {
			a.palButton("绘制", a.toggleThrough)
		}, func() {
			a.palButton("穿透", a.toggleThrough)
		})
		a.palButton("关闭", a.close)
	})
}

func (a *annotSession) palTool(kind int, label string) {
	apply := func() {
		a.tool = kind
		for i := range a.toolSig {
			a.toolSig[i].Set(i == kind)
		}
	}
	ui.Show(a.toolSig[kind], func() {
		a.palButtonActive(label, apply)
	}, func() {
		a.palButton(label, apply)
	})
}

func (a *annotSession) palColor(i int) {
	apply := func() {
		a.ink = annotPalette[i]
		for j := range a.inkSig {
			a.inkSig[j].Set(j == i)
		}
	}
	dot := func(active bool) {
		box := ui.Box().Style(sty.Width(18), sty.Height(18), sty.Radius(9),
			sty.Background(sty.RGB(annotPalette[i].R, annotPalette[i].G, annotPalette[i].B)))
		if active {
			box.Style(sty.BorderWidth(2), sty.BorderColor(sty.RGB(255, 255, 255)))
		}
		box.OnClick(apply)
	}
	ui.Show(a.inkSig[i], func() { dot(true) }, func() { dot(false) })
}

func (a *annotSession) palButton(label string, fn func()) {
	ui.Text(label).
		Style(sty.PaddingX(6), sty.PaddingY(4), sty.Radius(4), sty.FontSize(11),
			sty.TextColor(sty.RGB(236, 236, 240)),
			sty.Hover(sty.Background(sty.RGB(60, 60, 68))), uimotion.Colors()).
		OnClick(fn)
}

func (a *annotSession) palButtonActive(label string, fn func()) {
	ui.Text(label).
		Style(sty.PaddingX(6), sty.PaddingY(4), sty.Radius(4), sty.FontSize(11),
			sty.TextColor(sty.RGB(255, 255, 255)),
			sty.Background(sty.RGB(66, 110, 200))).
		OnClick(fn)
}

func (a *annotSession) pointer(ev ui.PointerEvent) {
	if a.closed || ev.Button != 0 || a.through.Peek() {
		return
	}
	pt := image.Pt(int(math.Round(float64(ev.X))), int(math.Round(float64(ev.Y))))
	pt = clampPoint(pt, a.rect.Dx(), a.rect.Dy())
	switch ev.Kind {
	case ui.PointerPress:
		a.startMark(pt)
		a.repaint()
	case ui.PointerMove:
		a.moveMark(pt)
		a.repaint()
	case ui.PointerRelease, ui.PointerCancel:
		a.endMark()
		a.repaint()
	}
}

func (a *annotSession) startMark(pt image.Point) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch a.tool {
	case annNumber:
		m := recMark{kind: annNumber, pts: []image.Point{pt}, ink: a.ink, width: a.width, num: a.number}
		a.number++
		a.marks = append(a.marks, m)
	case annPen:
		a.draft = &recMark{kind: annPen, pts: []image.Point{pt}, ink: a.ink, width: a.width}
	default:
		a.draft = &recMark{kind: a.tool, pts: []image.Point{pt, pt}, ink: a.ink, width: a.width}
	}
}

func (a *annotSession) moveMark(pt image.Point) {
	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.draft
	if d == nil {
		return
	}
	if d.kind == annPen {
		last := d.pts[len(d.pts)-1]
		if abs(last.X-pt.X)+abs(last.Y-pt.Y) < 2 {
			return
		}
		d.pts = append(d.pts, pt)
		return
	}
	if len(d.pts) >= 2 {
		d.pts[1] = pt
	}
}

func (a *annotSession) endMark() {
	a.mu.Lock()
	d := a.draft
	a.draft = nil
	if d != nil {
		if d.kind == annPen {
			if len(d.pts) >= 2 {
				a.marks = append(a.marks, *d)
			}
		} else if len(d.pts) >= 2 && !d.pts[0].Eq(d.pts[1]) {
			a.marks = append(a.marks, *d)
		}
	}
	a.mu.Unlock()
	a.bump()
}

func (a *annotSession) draw(p *ui.Painter) {
	// A one-step alpha fill keeps the layered window hit-testable without
	// visibly tinting the recording. The alpha is 1/255, not 1: sty takes
	// 0..1, and an opaque fill here blacked out the whole recorded area.
	p.Fill(ui.Rect{W: float32(a.rect.Dx()), H: float32(a.rect.Dy())},
		sty.RGBA(0, 0, 0, 1.0/255.0), 0)
	a.mu.Lock()
	marks := make([]recMark, 0, len(a.marks)+1)
	for _, m := range a.marks {
		marks = append(marks, m)
	}
	if a.draft != nil {
		marks = append(marks, *a.draft)
	}
	a.mu.Unlock()
	for _, m := range marks {
		drawMark(p, m)
	}
}

func drawMark(p *ui.Painter, m recMark) {
	ink := sty.RGBA(m.ink.R, m.ink.G, m.ink.B, float32(m.ink.A)/255)
	switch m.kind {
	case annRect:
		if len(m.pts) < 2 {
			return
		}
		x0, y0 := float32(m.pts[0].X), float32(m.pts[0].Y)
		x1, y1 := float32(m.pts[1].X), float32(m.pts[1].Y)
		w := float32(m.width)
		p.Line(x0, y0, x1, y0, w, ink)
		p.Line(x1, y0, x1, y1, w, ink)
		p.Line(x1, y1, x0, y1, w, ink)
		p.Line(x0, y1, x0, y0, w, ink)
	case annArrow:
		if len(m.pts) < 2 {
			return
		}
		drawArrow(p, m.pts[0], m.pts[1], float32(m.width), ink)
	case annPen:
		if len(m.pts) < 2 {
			return
		}
		pts := make([][2]float32, len(m.pts))
		for i, pt := range m.pts {
			pts[i] = [2]float32{float32(pt.X), float32(pt.Y)}
		}
		p.StrokePolyline(pts, float32(m.width), ink)
	case annNumber:
		pt := m.pts[0]
		r := float32(numberRadius(m.width))
		p.Fill(ui.Rect{X: float32(pt.X) - r, Y: float32(pt.Y) - r, W: r * 2, H: r * 2},
			ink, r)
		layout := p.ShapeText(strconv.Itoa(m.num),
			sty.Of(sty.FontSize(14), sty.TextColor(sty.RGB(255, 255, 255))), 60)
		p.Text(layout, float32(pt.X)-layout.Width/2, float32(pt.Y)-layout.Height/2,
			sty.RGB(255, 255, 255))
	}
}

func drawArrow(p *ui.Painter, from, to image.Point, width float32, ink sty.Color) {
	p.Line(float32(from.X), float32(from.Y), float32(to.X), float32(to.Y), width, ink)
	dx := float64(from.X - to.X)
	dy := float64(from.Y - to.Y)
	length := math.Hypot(dx, dy)
	if length < 1 {
		return
	}
	ux, uy := dx/length, dy/length
	size := float64(width)*3.2 + 6
	left := image.Pt(
		to.X+int(math.Round(ux*size-uy*size*0.55)),
		to.Y+int(math.Round(uy*size+ux*size*0.55)))
	right := image.Pt(
		to.X+int(math.Round(ux*size+uy*size*0.55)),
		to.Y+int(math.Round(uy*size-ux*size*0.55)))
	p.StrokePolyline([][2]float32{
		{float32(to.X), float32(to.Y)},
		{float32(left.X), float32(left.Y)},
		{float32(right.X), float32(right.Y)},
		{float32(to.X), float32(to.Y)},
	}, width, ink)
}

func numberRadius(width int) int {
	if width < 2 {
		width = 2
	}
	return 10 + width
}

func (a *annotSession) onKey(ev ui.KeyEvent) bool {
	switch ev.Key {
	case ui.KeyEscape:
		a.toggleThrough()
		return true
	case ui.KeyBackspace:
		a.undo()
		return true
	}
	return false
}

func (a *annotSession) undo() {
	a.mu.Lock()
	if len(a.marks) > 0 {
		a.marks = a.marks[:len(a.marks)-1]
	}
	a.mu.Unlock()
	a.repaint()
	a.bump()
}

func (a *annotSession) clear() {
	a.mu.Lock()
	a.marks = nil
	a.draft = nil
	a.number = 1
	a.mu.Unlock()
	a.repaint()
	a.bump()
}

func (a *annotSession) toggleThrough() {
	if a.canvas == nil {
		return
	}
	next := !a.through.Peek()
	a.through.Set(next)
	a.canvas.SetIgnoreMouseEvents(next)
}

func (a *annotSession) close() {
	a.closed = true
	a.mu.Lock()
	a.marks = nil
	a.draft = nil
	a.version++
	version := a.version
	a.mu.Unlock()
	path := a.path
	w, h := a.rect.Dx(), a.rect.Dy()
	go func() {
		if err := renderAnnotPNG(path, w, h, nil); err != nil {
			log.Printf("rec: clear annotations: %v", err)
			return
		}
		if err := a.mgr.send(annotMsg(path, version)); err != nil {
			log.Printf("rec: clear annotations: %v", err)
		}
	}()
	if a.canvas != nil {
		a.canvas.Destroy()
		a.canvas = nil
	}
	if a.pal != nil {
		a.pal.Destroy()
		a.pal = nil
	}
}

func (a *annotSession) destroy() {
	a.closed = true
	if a.canvas != nil {
		a.canvas.Destroy()
		a.canvas = nil
	}
	if a.pal != nil {
		a.pal.Destroy()
		a.pal = nil
	}
}

func (a *annotSession) repaint() {
	if a.canvas != nil {
		a.canvas.Invalidate()
	}
}

// bump coalesces mark edits into at most ~12 PNG renders per second.
func (a *annotSession) bump() {
	a.mu.Lock()
	if a.rendering {
		a.dirty = true
		a.mu.Unlock()
		return
	}
	a.rendering = true
	a.version++
	version := a.version
	marks := make([]recMark, len(a.marks))
	copy(marks, a.marks)
	a.mu.Unlock()

	go func() {
		if err := renderAnnotPNG(a.path, a.rect.Dx(), a.rect.Dy(), marks); err != nil {
			log.Printf("rec: annotation render: %v", err)
		} else if !a.closed {
			if err := a.mgr.send(annotMsg(a.path, version)); err != nil {
				log.Printf("rec: annotation send: %v", err)
			}
		}
		mygo.RunOnMain(func() {
			a.mu.Lock()
			a.rendering = false
			again := a.dirty && !a.closed
			a.dirty = false
			a.mu.Unlock()
			if again {
				a.bump()
			}
		})
	}()
}

func annotMsg(path string, version uint64) proto.Msg {
	return proto.Msg{T: proto.TRecordAnnot, AnnotPath: path, AnnotVersion: version}
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func clampPoint(p image.Point, w, h int) image.Point {
	if p.X < 0 {
		p.X = 0
	}
	if p.Y < 0 {
		p.Y = 0
	}
	if p.X > w {
		p.X = w
	}
	if p.Y > h {
		p.Y = h
	}
	return p
}
