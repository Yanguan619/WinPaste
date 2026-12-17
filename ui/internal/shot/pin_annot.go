//go:build !noscreencapture

package shot

import (
	"image"
	"image/color"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo"
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/uimotion"
)

// annotCell is one button in the in-place annotation toolbar: either a tool
// from the shared tool palette or an action such as undo/done.
type annotCell struct {
	kind   toolKind
	icon   *ui.SVG
	glyph  string
	label  string
	accent bool
	fn     func()
}

// beginAnnot enters annotation mode inside the pin window itself. The marks
// live in the pin's own painter until Enter or the done button bakes them
// into the bitmap, so no second window is involved.
func (p *pinWindow) beginAnnot() {
	if p.img == nil || p.annotating {
		return
	}
	if p.thumb {
		p.toggleThumb()
	}
	if p.marksHidden {
		p.marksHidden = false
		p.applyDisplay()
	}
	p.annotating = true
	p.annotAnnots = nil
	p.annotDraft = nil
	p.annotUndo = nil
	p.annotRedo = nil
	p.annotNext = 1
	p.annotInk = color.RGBA{229, 72, 77, 255}
	p.annotTool.Set(toolRect)
	p.annotEditOn.Set(false)
	p.annotLivePause = p.livePause
	if p.liveHwnd != 0 {
		p.livePause = true
	}
	p.menuOpen.Set(false)
	p.hover.Set(false)
	p.annotOn.Set(true)
	if p.win != nil {
		p.win.Focus()
		p.win.Invalidate()
	}
}

// annotSize is the image's DIP size. Without a window (tests, headless
// export) the bitmap's own pixel size is the only scale available.
func (p *pinWindow) annotSize() (float64, float64) {
	if p.win == nil && p.img != nil {
		b := p.img.Bounds()
		return math.Max(1, float64(b.Dx())), math.Max(1, float64(b.Dy()))
	}
	return p.contentDIP()
}

// finishAnnot leaves annotation mode. save bakes the session into the pin;
// otherwise the marks are dropped and the image stays as it was.
func (p *pinWindow) finishAnnot(save bool) {
	if !p.annotating {
		return
	}
	if p.annotEditOn.Peek() {
		p.commitAnnotText()
	}
	marks := cloneAnnotations(p.annotAnnots)
	p.annotating = false
	p.annotDraft = nil
	p.annotOn.Set(false)
	p.annotEditOn.Set(false)
	p.annotEditInput = nil
	p.livePause = p.annotLivePause
	if save && len(marks) > 0 && p.img != nil {
		w, h := p.annotSize()
		b := p.img.Bounds()
		if w > 0 && h > 0 && b.Dx() > 0 && b.Dy() > 0 {
			sx := float64(b.Dx()) / w
			sy := float64(b.Dy()) / h
			for i := range marks {
				scalePoints(&marks[i], float32(sx), float32(sy))
			}
			p.applyAnnotations(marks)
		}
	}
	p.annotAnnots = nil
	p.annotUndo = nil
	p.annotRedo = nil
	if p.win != nil {
		p.win.Invalidate()
		p.win.Focus()
		if cur, err := CursorPos(); err == nil {
			if r := windowPhysical(p.win.NativeHandle()); !r.Empty() &&
				image.Pt(cur.X, cur.Y).In(r) {
				p.hover.Set(true)
			}
		}
	}
}

// annotCtx builds a drawing context for the in-place marks. The overlay's
// drawAnnotation methods only read these fields, so the pin reuses them
// instead of keeping a second copy of every mark renderer.
func (p *pinWindow) annotCtx(inner ui.Rect) *overlay {
	return &overlay{
		src:        p.img,
		bmp:        p.bmp,
		dipW:       inner.W,
		dipH:       inner.H,
		sel:        rectF{W: float64(inner.W), H: float64(inner.H)},
		markInk:    p.annotInk,
		spotAlpha:  0.62,
		waterSize:  22,
		waterAlpha: 0.62,
		waterColor: color.RGBA{255, 255, 255, 255},
		zoomFactor: 2.4,
	}
}

// annotPaint draws the live marks over the pin's own image. Marks are stored
// relative to the image, so the painter is translated by the content offset.
func (p *pinWindow) annotPaint(painter *ui.Painter, inner ui.Rect) {
	if inner.W < 1 || inner.H < 1 || p.bmp == nil {
		return
	}
	ctx := p.annotCtx(inner)
	clip := rectF{X: float64(inner.X), Y: float64(inner.Y),
		W: float64(inner.W), H: float64(inner.H)}
	painter.ClipPath(rectPath(clip), func() {
		painter.Transform(ui.Translation(inner.X, inner.Y), func() {
			for i := range p.annotAnnots {
				ctx.drawAnnotation(painter, &p.annotAnnots[i])
			}
			if p.annotDraft != nil {
				ctx.drawAnnotation(painter, p.annotDraft)
			}
		})
	})
}

func (p *pinWindow) annotPointer(ev ui.PointerEvent) {
	if ev.Button != 0 {
		return
	}
	if ev.Kind == ui.PointerPress && ev.Clicks > 1 {
		return
	}
	pad := float64(p.padDIP())
	cw, ch := p.annotSize()
	x := clampFloat(float64(ev.X)-pad, 0, cw)
	y := clampFloat(float64(ev.Y)-pad, 0, ch)
	pt := ui.Point{X: float32(x), Y: float32(y)}
	switch ev.Kind {
	case ui.PointerPress:
		if p.win != nil {
			p.win.Focus()
		}
		switch p.annotTool.Peek() {
		case toolText:
			p.beginAnnotText(pt)
		case toolNumber:
			p.pushAnnotUndo()
			p.annotAnnots = append(p.annotAnnots, annotation{
				kind: toolNumber, a: pt, number: p.annotNext, ink: p.annotInk,
			})
			p.annotNext++
			p.repaintAnnot()
		default:
			p.annotDraft = &annotation{kind: p.annotTool.Peek(), a: pt, b: pt, ink: p.annotInk}
			if p.annotDraft.kind == toolPen || p.annotDraft.kind == toolHighlighter ||
				p.annotDraft.kind == toolPolyline {
				p.annotDraft.points = []ui.Point{pt}
			}
		}
	case ui.PointerMove:
		d := p.annotDraft
		if d == nil {
			return
		}
		switch d.kind {
		case toolPen, toolHighlighter, toolPolyline:
			if ev.Mods&ui.Shift != 0 && d.kind == toolPen {
				d.points = []ui.Point{d.points[0], pt}
				break
			}
			if len(d.points) > 0 {
				last := d.points[len(d.points)-1]
				if math.Hypot(float64(pt.X-last.X), float64(pt.Y-last.Y)) < 1.5 {
					return
				}
			}
			d.points = append(d.points, pt)
		default:
			if ev.Mods&ui.Shift != 0 && (d.kind == toolArrow || d.kind == toolPolyline) {
				pt = snapAngle(d.a, pt)
			}
			d.b = pt
		}
		p.repaintAnnot()
	case ui.PointerRelease, ui.PointerCancel:
		p.commitAnnotDraft()
	}
}

func (p *pinWindow) commitAnnotDraft() {
	if p.annotDraft == nil {
		return
	}
	d := *p.annotDraft
	p.annotDraft = nil
	valid := true
	switch d.kind {
	case toolRect, toolEllipse, toolMosaic, toolSpotlight, toolMagnifier:
		r := annotationRect(d)
		valid = r.W >= 4 && r.H >= 4
	case toolArrow:
		valid = math.Hypot(float64(d.b.X-d.a.X), float64(d.b.Y-d.a.Y)) >= 6
	case toolPen, toolHighlighter, toolPolyline:
		valid = len(d.points) >= 2
	}
	if !valid {
		p.repaintAnnot()
		return
	}
	p.pushAnnotUndo()
	if d.kind == toolEraser {
		r := annotationRect(d)
		kept := p.annotAnnots[:0]
		for _, a := range p.annotAnnots {
			if !annotationTouches(a, r) {
				kept = append(kept, a)
			}
		}
		p.annotAnnots = kept
	} else {
		p.annotAnnots = append(p.annotAnnots, d)
	}
	p.repaintAnnot()
}

func (p *pinWindow) pushAnnotUndo() {
	p.annotUndo = append(p.annotUndo, cloneAnnotations(p.annotAnnots))
	p.annotRedo = nil
}

func (p *pinWindow) undoAnnot() {
	if len(p.annotUndo) == 0 {
		return
	}
	p.annotRedo = append(p.annotRedo, cloneAnnotations(p.annotAnnots))
	p.annotAnnots = p.annotUndo[len(p.annotUndo)-1]
	p.annotUndo = p.annotUndo[:len(p.annotUndo)-1]
	p.annotNext = renumber(p.annotAnnots)
	p.repaintAnnot()
}

func (p *pinWindow) redoAnnot() {
	if len(p.annotRedo) == 0 {
		return
	}
	p.annotUndo = append(p.annotUndo, cloneAnnotations(p.annotAnnots))
	p.annotAnnots = p.annotRedo[len(p.annotRedo)-1]
	p.annotRedo = p.annotRedo[:len(p.annotRedo)-1]
	p.annotNext = renumber(p.annotAnnots)
	p.repaintAnnot()
}

func (p *pinWindow) setAnnotTool(k toolKind) {
	if p.annotDraft != nil {
		return
	}
	p.annotTool.Set(k)
	p.repaintAnnot()
}

func (p *pinWindow) beginAnnotText(pt ui.Point) {
	cw, ch := p.annotSize()
	at := pt
	if x := float64(at.X); x+244 > cw {
		at.X = float32(math.Max(4, cw-244))
	}
	if y := float64(at.Y); y+34 > ch {
		at.Y = float32(math.Max(4, ch-34))
	}
	p.annotEditAt = at
	p.annotEditVal.Set("")
	p.annotEditOn.Set(true)
	p.repaintAnnot()
}

func (p *pinWindow) annotTextEditor() {
	cw, _ := p.annotSize()
	pad := float64(p.padDIP())
	width := math.Min(240, math.Max(80, cw-8))
	x := pad + math.Min(float64(p.annotEditAt.X), math.Max(0, cw-width-4))
	y := pad + math.Max(0, float64(p.annotEditAt.Y))
	in := ui.TextInput(p.annotEditVal)
	in.Style(sty.Position(sty.Absolute), sty.Left(float32(x)), sty.Top(float32(y)),
		sty.Width(float32(width)), sty.Height(30), sty.PaddingX(6),
		sty.Radius(4), sty.Background(toolbarBg),
		sty.BorderWidth(1), sty.BorderColor(overlayAccent),
		sty.FontSize(14), sty.TextColor(sty.RGB(28, 30, 34)))
	in.Placeholder("输入文字，Enter 确认")
	in.OnSubmit(func() { p.commitAnnotText() })
	in.OnTextKey(func(k ui.TextKey) bool {
		if k.Key == ui.KeyEscape {
			p.cancelAnnotText()
			return true
		}
		return false
	})
	in.OnFocus(func(focused bool) {
		if !focused && p.annotEditOn.Peek() {
			p.commitAnnotText()
		}
	})
	p.annotEditInput = in
	time.AfterFunc(10*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			if p.annotating && p.annotEditInput == in && p.annotEditOn.Peek() {
				in.Focus()
			}
		})
	})
}

func (p *pinWindow) commitAnnotText() {
	if !p.annotEditOn.Peek() {
		return
	}
	text := strings.TrimSpace(p.annotEditVal.Get())
	at := p.annotEditAt
	p.annotEditOn.Set(false)
	p.annotEditInput = nil
	if text != "" {
		p.pushAnnotUndo()
		w, _ := p.annotSize()
		p.annotAnnots = append(p.annotAnnots, annotation{
			kind: toolText, a: at, text: text, size: textFontSize,
			family: defaultTextFamily, wrap: textWrapDIP(w),
			ink: p.annotInk,
		})
	}
	p.repaintAnnot()
	p.focusAnnotCanvas()
}

func (p *pinWindow) cancelAnnotText() {
	if !p.annotEditOn.Peek() {
		return
	}
	p.annotEditOn.Set(false)
	p.annotEditInput = nil
	p.repaintAnnot()
	p.focusAnnotCanvas()
}

func (p *pinWindow) focusAnnotCanvas() {
	time.AfterFunc(10*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			if p.win != nil && p.annotating {
				p.win.Focus()
			}
		})
	})
}

func (p *pinWindow) repaintAnnot() {
	if p.win != nil {
		p.win.Invalidate()
	}
}

func (p *pinWindow) annotKey(k ui.KeyEvent) bool {
	if p.annotEditOn.Peek() {
		return false
	}
	if k.Mods&ui.Alt != 0 {
		if k.Key == ui.KeyX {
			p.cycleAnnotInk()
			return true
		}
		return false
	}
	if k.Mods&ui.Ctrl != 0 {
		switch k.Key {
		case ui.KeyZ:
			if k.Mods&ui.Shift != 0 {
				p.redoAnnot()
			} else {
				p.undoAnnot()
			}
			return true
		case ui.KeyY:
			p.redoAnnot()
			return true
		case ui.KeyS:
			p.finishAnnot(true)
			p.saveAs()
			return true
		case ui.KeyW:
			p.finishAnnot(false)
			return true
		}
		return true
	}
	switch k.Key {
	case ui.KeyEscape:
		if p.annotDraft != nil {
			p.annotDraft = nil
			p.repaintAnnot()
			return true
		}
		p.finishAnnot(false)
		return true
	case ui.KeyEnter:
		if p.annotDraft != nil {
			p.commitAnnotDraft()
		} else {
			p.finishAnnot(true)
		}
		return true
	}
	if k.Mods != 0 {
		return false
	}
	switch k.Key {
	case ui.KeyR:
		p.setAnnotTool(toolRect)
	case ui.KeyO:
		p.setAnnotTool(toolEllipse)
	case ui.KeyA:
		p.setAnnotTool(toolArrow)
	case ui.KeyU:
		p.setAnnotTool(toolPolyline)
	case ui.KeyP:
		p.setAnnotTool(toolPen)
	case ui.KeyH:
		p.setAnnotTool(toolHighlighter)
	case ui.KeyT:
		p.setAnnotTool(toolText)
	case ui.KeyN:
		p.setAnnotTool(toolNumber)
	case ui.KeyM:
		p.setAnnotTool(toolMosaic)
	case ui.KeyE:
		p.setAnnotTool(toolEraser)
	case ui.KeyW:
		p.setAnnotTool(toolWatermark)
	case ui.KeyQ:
		p.setAnnotTool(toolSpotlight)
	case ui.KeyZ:
		p.setAnnotTool(toolMagnifier)
	default:
		return false
	}
	return true
}

func (p *pinWindow) cycleAnnotInk() {
	idx := 0
	for i, m := range markColors {
		if m.c == p.annotInk {
			idx = i
			break
		}
	}
	next := markColors[(idx+1)%len(markColors)]
	p.annotInk = next.c
	p.toast("标注颜色：" + next.name)
}

// annotBar floats the tool palette inside the pin. Buttons wrap into as many
// rows as the image width needs, so narrow pins stay usable.
func (p *pinWindow) annotBar() {
	cw, ch := p.annotSize()
	pad := p.padDIP()
	const size = 24
	perRow := max(2, int((cw-8)/size))
	maxRows := max(1, min(3, int(ch*0.6/size)))
	budget := max(2, perRow*maxRows)
	actions := []annotCell{
		{glyph: "↶", label: "撤销 (Ctrl+Z)", fn: p.undoAnnot},
		{glyph: "↷", label: "重做 (Ctrl+Y)", fn: p.redoAnnot},
		{glyph: "✓", label: "完成 (Enter)", accent: true, fn: func() { p.finishAnnot(true) }},
		{glyph: "✕", label: "取消 (Esc)", fn: func() { p.finishAnnot(false) }},
	}
	if budget < len(actions)+2 {
		actions = actions[2:]
	}
	tools := p.annotTools()
	if room := budget - len(actions); room < len(tools) {
		tools = trimAnnotTools(tools, max(0, room))
	}
	cells := make([]annotCell, 0, len(tools)+len(actions))
	for _, k := range tools {
		def := toolDefOf(k)
		cells = append(cells, annotCell{kind: k, icon: def.icon,
			label: def.label + " (" + annotHotkey(k) + ")"})
	}
	cells = append(cells, actions...)
	bar := ui.Box().
		Style(sty.Position(sty.Absolute), sty.Left(pad+6), sty.Top(pad+6),
			sty.Padding(3), sty.Radius(8),
			sty.Background(sty.RGBA(28, 28, 32, 0.94)),
			sty.BorderWidth(1), sty.BorderColor(sty.RGBA(255, 255, 255, 0.18)),
			sty.Shadow(sty.BoxShadow{Y: 6, Blur: 16, Color: sty.RGBA(0, 0, 0, 0.28)}))
	bar.Children(func() {
		col := ui.Box().Style(sty.Gap(1))
		col.Children(func() {
			for i := 0; i < len(cells); i += perRow {
				row := ui.Row().Style(sty.Gap(1), sty.Align(sty.Center))
				end := min(i+perRow, len(cells))
				row.Children(func() {
					for _, c := range cells[i:end] {
						p.annotButton(c)
					}
				})
			}
		})
	})
}

func annotHotkey(k toolKind) string {
	switch k {
	case toolRect:
		return "R"
	case toolEllipse:
		return "O"
	case toolPolyline:
		return "U"
	case toolArrow:
		return "A"
	case toolPen:
		return "P"
	case toolHighlighter:
		return "H"
	case toolText:
		return "T"
	case toolNumber:
		return "N"
	case toolMosaic:
		return "M"
	case toolEraser:
		return "E"
	case toolSpotlight:
		return "Q"
	case toolWatermark:
		return "W"
	case toolMagnifier:
		return "Z"
	}
	return ""
}

func (p *pinWindow) annotButton(c annotCell) {
	btn := ui.Box().
		Style(sty.Width(22), sty.Height(22), sty.Radius(4),
			sty.Align(sty.Center), sty.Justify(sty.Center),
			sty.Hover(sty.Background(toolbarHoverBg)), uimotion.Colors())
	if c.icon != nil {
		kind := c.kind
		btn = btn.Style(sty.Background(func() sty.Color {
			if p.annotTool.Peek() == kind {
				return toolbarActiveBg
			}
			return sty.RGBA(0, 0, 0, 0)
		})).Tooltip(c.label)
		btn.OnClick(func() { p.setAnnotTool(kind) })
		btn.Children(func() {
			ui.Icon(c.icon).Style(sty.FontSize(15), sty.TextColor(func() sty.Color {
				if p.annotTool.Peek() == kind {
					return toolbarActiveFg
				}
				return toolbarInk
			}))
		})
		return
	}
	bg, ink := sty.RGBA(0, 0, 0, 0), toolbarInk
	if c.accent {
		bg, ink = toolbarActiveBg, toolbarActiveFg
	}
	btn = btn.Style(sty.Background(bg)).Tooltip(c.label)
	btn.OnClick(func() {
		p.commitAnnotText()
		c.fn()
	})
	btn.Children(func() {
		ui.Text(c.glyph).Style(sty.FontSize(13), sty.TextColor(ink))
	})
}

// annotTools mirrors the screenshot toolbar, minus the selection tool and
// OCR-driven auto mosaic that make no sense without a captured screen.
func (p *pinWindow) annotTools() []toolKind {
	order := defaultToolOrder()
	hidden := map[toolKind]bool{}
	if p.mgr != nil {
		if len(p.mgr.opts.ToolOrder) > 0 {
			order = p.mgr.opts.ToolOrder
		}
		for _, k := range p.mgr.opts.HiddenTools {
			hidden[k] = true
		}
	}
	out := make([]toolKind, 0, len(order))
	for _, k := range order {
		if k == toolMove || k == toolAutoMosaic || hidden[k] {
			continue
		}
		out = append(out, k)
	}
	if len(out) == 0 {
		out = []toolKind{toolRect, toolEllipse, toolArrow, toolPen,
			toolHighlighter, toolText, toolNumber, toolMosaic, toolEraser}
	}
	return out
}

// trimAnnotTools keeps the most useful tools when a small pin cannot fit the
// whole palette. The full set stays reachable through the shortcuts.
func trimAnnotTools(tools []toolKind, n int) []toolKind {
	if n >= len(tools) {
		return tools
	}
	priority := []toolKind{toolRect, toolArrow, toolPen, toolHighlighter,
		toolText, toolMosaic, toolNumber, toolEllipse, toolEraser,
		toolPolyline, toolSpotlight, toolWatermark, toolMagnifier}
	have := make(map[toolKind]bool, len(tools))
	for _, k := range tools {
		have[k] = true
	}
	out := make([]toolKind, 0, n)
	for _, k := range priority {
		if n <= 0 {
			break
		}
		if have[k] {
			out = append(out, k)
			n--
		}
	}
	return out
}
