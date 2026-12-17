//go:build !noscreencapture

package shot

import (
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
	"github.com/winpaste/ui/internal/uimotion"
)

// shotMode is the active screenshot shape. Ctrl+Tab cycles them.
type shotMode int

const (
	modeRect shotMode = iota
	modeFree
	modePolygon
	modeWindow
	modeMulti
)

func (m shotMode) label() string {
	switch m {
	case modeFree:
		return "自由"
	case modePolygon:
		return "多边形"
	case modeWindow:
		return "窗口"
	case modeMulti:
		return "多窗口"
	default:
		return "矩形"
	}
}

func (m shotMode) next() shotMode { return (m + 1) % 5 }

// guideMode draws thirds, center lines or a grid over the selection.
type guideMode int

const (
	guideNone guideMode = iota
	guideThirds
	guideCenter
	guideGrid
)

func (g guideMode) next() guideMode { return (g + 1) % 4 }

func (o *overlay) ensureUI() {
	if o.colorSig == nil {
		o.colorSig = ui.NewSignal("")
	}
	if o.infoSig == nil {
		o.infoSig = ui.NewSignal("")
	}
	if o.sizeW == nil {
		o.sizeW = ui.NewSignal("0")
	}
	if o.sizeH == nil {
		o.sizeH = ui.NewSignal("0")
	}
	if o.unitPX == nil {
		o.unitPX = ui.NewSignal(false)
	}
	if o.ratioLock == nil {
		o.ratioLock = ui.NewSignal(false)
	}
	if o.ocrOn == nil {
		o.ocrOn = ui.NewSignal(false)
	}
	if o.ocrText == nil {
		o.ocrText = ui.NewSignal("")
	}
}

func (o *overlay) scaleX() float64 {
	if o.bmp == nil || o.dipW <= 0 {
		return 1
	}
	bw, _ := o.bmp.Size()
	return float64(bw) / float64(o.dipW)
}

func (o *overlay) scaleY() float64 {
	if o.bmp == nil || o.dipH <= 0 {
		return 1
	}
	_, bh := o.bmp.Size()
	return float64(bh) / float64(o.dipH)
}

func (o *overlay) physicalRect(r rectF) image.Rectangle {
	sx, sy := o.scaleX(), o.scaleY()
	return image.Rect(
		o.phys.Min.X+int(math.Round(r.X*sx)),
		o.phys.Min.Y+int(math.Round(r.Y*sy)),
		o.phys.Min.X+int(math.Round((r.X+r.W)*sx)),
		o.phys.Min.Y+int(math.Round((r.Y+r.H)*sy)),
	)
}

func (o *overlay) setCursor(x, y float32) {
	o.cursorX, o.cursorY = x, y
	o.cursorValid = true
	o.updateInfo()
}

func (o *overlay) updateInfo() {
	o.ensureUI()
	sx, sy := o.scaleX(), o.scaleY()
	if !o.sizeEditing {
		if o.unitPX.Peek() {
			o.sizeW.Set(itoa(round(o.sel.W * sx)))
			o.sizeH.Set(itoa(round(o.sel.H * sy)))
		} else {
			o.sizeW.Set(itoa(round(o.sel.W)))
			o.sizeH.Set(itoa(round(o.sel.H)))
		}
	}
	pos := "—"
	if !o.sel.empty() {
		pr := o.physicalRect(o.sel)
		pos = fmt.Sprintf("%d,%d", pr.Min.X, pr.Min.Y)
	}
	col := ""
	if o.cursorValid {
		col = formatColor(o.colorAt(o.cursorX, o.cursorY), o.colorFmt)
		o.colorSig.Set(col)
	}
	o.infoSig.Set(fmt.Sprintf("%s  %s  %s", o.shotMode.label(), pos, col))
}

// applySizeEdit turns the width/height inputs into a selection anchored at
// its top-left corner, keeping the locked ratio when it is on.
func (o *overlay) applySizeEdit() {
	sx, sy := o.scaleX(), o.scaleY()
	w, errW := strconv.ParseFloat(strings.TrimSpace(o.sizeW.Peek()), 64)
	h, errH := strconv.ParseFloat(strings.TrimSpace(o.sizeH.Peek()), 64)
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		o.updateInfo()
		return
	}
	if o.unitPX.Peek() {
		w /= sx
		h /= sy
	}
	if o.ratioLock.Peek() && !o.sel.empty() {
		w, h = withAspect(w, h, o.sel.W/o.sel.H)
	}
	w = min(w, float64(o.dipW)-o.sel.X)
	h = min(h, float64(o.dipH)-o.sel.Y)
	o.sel.W, o.sel.H = max(1, w), max(1, h)
	o.syncSelection()
}

func (o *overlay) infoBar() {
	o.ensureUI()
	btn := func(label func() string, fn func()) {
		b := ui.Text(label).
			Style(sty.PaddingX(7), sty.PaddingY(4), sty.Radius(5),
				sty.FontSize(11), sty.TextColor(sty.RGB(238, 240, 245)),
				sty.Background(sty.RGBA(255, 255, 255, 0.10)),
				sty.Hover(sty.Background(sty.RGBA(255, 255, 255, 0.20))),
				sty.Cursor(sty.CursorPointer), uimotion.Colors())
		b.OnClick(fn)
	}
	input := func(sig *ui.Signal[string]) {
		in := ui.TextInput(sig)
		in.Style(sty.Width(54), sty.Height(24), sty.PaddingX(5),
			sty.Radius(5), sty.FontSize(12),
			sty.Background(sty.RGBA(255, 255, 255, 0.12)),
			sty.TextColor(sty.RGB(255, 255, 255)),
			sty.BorderWidth(1), sty.BorderColor(sty.RGBA(255, 255, 255, 0.18)))
		in.OnFocus(func(f bool) { o.sizeEditing = f })
		in.OnSubmit(func() {
			o.sizeEditing = false
			o.applySizeEdit()
			o.focusCanvas()
		})
	}
	bar := ui.Row().
		Style(sty.Position(sty.Absolute), sty.Left(12), sty.Top(12),
			sty.Height(32), sty.PaddingX(6), sty.Gap(6),
			sty.Radius(9), sty.Background(sty.RGBA(24, 25, 30, 0.92)),
			sty.BorderWidth(1), sty.BorderColor(sty.RGBA(255, 255, 255, 0.12)),
			sty.Align(sty.Center))
	bar.Children(func() {
		input(o.sizeW)
		ui.Text("×").Style(sty.FontSize(11), sty.TextColor(sty.RGB(170, 175, 185)))
		input(o.sizeH)
		btn(func() string {
			if o.unitPX.Peek() {
				return "px"
			}
			return "dp"
		}, func() {
			o.unitPX.Set(!o.unitPX.Peek())
			o.updateInfo()
		})
		btn(func() string {
			if o.ratioLock.Peek() {
				return "锁比例"
			}
			return "自由"
		}, func() { o.ratioLock.Set(!o.ratioLock.Peek()) })
		btn(o.guideLabel, func() {
			o.guide = o.guide.next()
			o.canvas.Repaint()
		})
		btn(func() string { return o.shotMode.label() }, o.cycleMode)
		ui.Text(o.infoSig).Style(sty.FontSize(11), sty.TextColor(sty.RGB(210, 214, 222)))
		btn(func() string { return o.colorFmt.label() }, func() {
			o.colorFmt = o.colorFmt.next()
			o.updateInfo()
		})
	})
}

func (o *overlay) guideLabel() string {
	switch o.guide {
	case guideThirds:
		return "三分线"
	case guideCenter:
		return "中心线"
	case guideGrid:
		return "网格"
	default:
		return "参考线"
	}
}

func (o *overlay) cycleMode() {
	o.shotMode = o.shotMode.next()
	o.targets = nil
	o.targetIdx = -1
	if o.shotMode == modeWindow || o.shotMode == modeMulti {
		o.refreshTargets()
	}
	o.updateInfo()
	o.canvas.Repaint()
}

func (o *overlay) refreshTargets() {
	o.targets = enumerateSnapTargets(o.phys, o.dipW, o.dipH, uint32(os.Getpid()))
	if len(o.contours) > 0 {
		o.targets = append(o.targets, o.contours...)
		o.targets = sortSnapTargets(o.targets)
		for i := range o.targets {
			o.targets[i].Rect = clampRect(o.targets[i].Rect, float64(o.dipW), float64(o.dipH))
		}
	}
	o.targetIdx = -1
	// Refresh can land while the pointer is already parked over a window
	// (initial open or contour scan finishing). Re-evaluate once so the hover
	// outline appears without requiring another mouse move.
	if o.cursorValid && o.mode == dragNone && !o.hasSel.Peek() {
		o.targetIdx = pickHoverTarget(o.targets, o.cursorX, o.cursorY)
	}
}

// updateHoverTarget highlights the topmost window under the cursor before a
// selection exists. Every interactive region mode gets the same hover
// recognition: rect and freehand outline the window they would fall back to,
// window and multi-window preview what a click would add. Polygon keeps its
// own point flow.
func (o *overlay) updateHoverTarget(x, y float32) {
	switch o.shotMode {
	case modeRect, modeFree, modeWindow, modeMulti:
	default:
		return
	}
	if len(o.targets) == 0 {
		return
	}
	idx := pickHoverTarget(o.targets, x, y)
	if idx != o.targetIdx {
		o.targetIdx = idx
		o.canvas.Repaint()
	}
}

// seedCursor places the cursor from Win32 at overlay opening so the window
// under the pointer is outlined on the first frame, before any move event.
func (o *overlay) seedCursor() {
	if o.cursorValid {
		return
	}
	pt, err := CursorPos()
	if err != nil {
		return
	}
	scale := float64(o.phys.Dx()) / float64(o.dipW)
	if o.dipW <= 0 || scale <= 0 {
		return
	}
	yScale := float64(o.phys.Dy()) / float64(o.dipH)
	if o.dipH <= 0 || yScale <= 0 {
		return
	}
	o.setCursor(float32(float64(pt.X-o.phys.Min.X)/scale),
		float32(float64(pt.Y-o.phys.Min.Y)/yScale))
}

// uiaThrottle keeps the UIA round trip off the mouse-move hot path. The
// engine answers in a few milliseconds; 90 ms is fast enough to feel live
// and slow enough that a sweep across a window sends a handful of probes.
const uiaThrottle = 90 * time.Millisecond

// scheduleUia asks the engine which control is under the pointer. Requests
// are coalesced: an in-flight probe is superseded by the next one, and stale
// answers are dropped by seq.
func (o *overlay) scheduleUia() {
	if o.mgr == nil || o.mgr.send == nil || o.closed || !o.cursorValid {
		return
	}
	if o.mode != dragNone || o.hasSel.Peek() || o.long != nil {
		return
	}
	if o.targetIdx >= 0 && o.targetIdx < len(o.targets) && o.targets[o.targetIdx].UIA {
		return
	}
	wait := uiaThrottle - time.Since(o.uiaAt)
	if wait <= 0 {
		o.sendUia()
		return
	}
	if o.uiaTimer != nil {
		o.uiaTimer.Stop()
	}
	o.uiaTimer = time.AfterFunc(wait, func() {
		mygo.RunOnMain(func() { o.sendUia() })
	})
}

func (o *overlay) sendUia() {
	if o.closed || o.mgr == nil || !o.cursorValid {
		return
	}
	if o.mode != dragNone || o.hasSel.Peek() || o.long != nil {
		return
	}
	win := pickSnapTarget(o.targets, o.cursorX, o.cursorY)
	if win < 0 || o.targets[win].HWND == 0 {
		return
	}
	sx, sy := o.scaleX(), o.scaleY()
	x := o.phys.Min.X + int(math.Round(float64(o.cursorX)*sx))
	y := o.phys.Min.Y + int(math.Round(float64(o.cursorY)*sy))
	o.uiaSeq++
	o.uiaAt = time.Now()
	_ = o.mgr.send(proto.Msg{
		T:          proto.TUiaElement,
		X:          x,
		Y:          y,
		Seq:        o.uiaSeq,
		WindowHwnd: strconv.FormatUint(uint64(o.targets[win].HWND), 10),
	})
}

// applyUiaElement merges the engine's answer as an element target. It is
// additive: HWND children and contours stay, so Tab can still walk them.
func (o *overlay) applyUiaElement(msg proto.Msg) {
	if o.closed || msg.Seq != o.uiaSeq {
		return
	}
	keep := o.targets[:0]
	for _, t := range o.targets {
		if !t.UIA {
			keep = append(keep, t)
		}
	}
	o.targets = keep
	// The removed element may have been the highlighted one; re-pick before
	// any early return so targetIdx never points at a stale index.
	if o.cursorValid {
		o.targetIdx = pickHoverTarget(o.targets, o.cursorX, o.cursorY)
	} else {
		o.targetIdx = -1
	}
	if msg.W < 16 || msg.H < 12 || o.dipW <= 0 || o.dipH <= 0 {
		o.canvas.Repaint()
		return
	}
	scale := float64(o.phys.Dx()) / float64(o.dipW)
	yScale := float64(o.phys.Dy()) / float64(o.dipH)
	if scale <= 0 || yScale <= 0 {
		return
	}
	phys := image.Rect(msg.X, msg.Y, msg.X+msg.W, msg.Y+msg.H).Intersect(o.phys)
	if phys.Dx() < 16 || phys.Dy() < 12 {
		return
	}
	dip := physToDip(phys, o.phys, scale)
	cx, cy := float32(dip.X+dip.W/2), float32(dip.Y+dip.H/2)
	winIdx := pickSnapTarget(o.targets, cx, cy)
	if winIdx < 0 {
		o.canvas.Repaint()
		return
	}
	win := o.targets[winIdx]
	// A control the size of its window adds nothing: the window outline
	// already says the same thing.
	if float64(phys.Dx()*phys.Dy()) >= win.Area*0.92 {
		o.canvas.Repaint()
		return
	}
	t := snapTarget{
		HWND:    win.HWND,
		Parent:  win.HWND,
		PID:     win.PID,
		Z:       win.Z,
		AppName: win.AppName,
		ExePath: win.ExePath,
		Class:   msg.Role,
		Title:   msg.Text,
		Rect:    dip,
		Phys:    phys,
		Element: true,
		UIA:     true,
		Area:    float64(phys.Dx() * phys.Dy()),
	}
	// Prepend so the UIA control wins the rectangle-dedup against a coarse
	// HWND/contour box that happens to share its bounds.
	o.targets = sortSnapTargets(append([]snapTarget{t}, o.targets...))
	o.targetIdx = pickHoverTarget(o.targets, o.cursorX, o.cursorY)
	o.canvas.Repaint()
}

// startContourScan finds HWND-less UI elements once, off the UI thread. The
// screenshot is immutable for this overlay, so the goroutine can read it
// without a lock; only the finished boxes hop back to the main thread.
func (o *overlay) startContourScan() {
	if o.scanned || o.src == nil {
		return
	}
	o.scanned = true
	img := o.src
	go func() {
		boxes := detectContours(img)
		mygo.RunOnMain(func() {
			if o.closed {
				return
			}
			o.mergeContours(boxes)
			o.canvas.Repaint()
		})
	}()
}

// mergeContours attaches edge boxes to their top-level window so Tab can
// cycle window → contour → HWND child. Frames that merely repeat a window
// border are dropped; without that every window would gain a useless twin.
func (o *overlay) mergeContours(boxes []contourBox) {
	if len(boxes) == 0 {
		return
	}
	if len(o.targets) == 0 {
		o.targets = enumerateSnapTargets(o.phys, o.dipW, o.dipH, uint32(os.Getpid()))
	}
	scale := 1.0
	if o.dipW > 0 {
		scale = float64(o.phys.Dx()) / float64(o.dipW)
	}
	var out []snapTarget
	for _, box := range boxes {
		phys := box.Phys.Intersect(o.phys)
		if phys.Dx() < 12 || phys.Dy() < 12 {
			continue
		}
		cx, cy := (phys.Min.X+phys.Max.X)/2, (phys.Min.Y+phys.Max.Y)/2
		parent := -1
		for i := range o.targets {
			t := &o.targets[i]
			if t.Element || !image.Pt(cx, cy).In(t.Phys) {
				continue
			}
			if nearRect(t.Phys, phys, 3) {
				parent = -2
				break
			}
			if parent < 0 || t.Area < o.targets[parent].Area {
				parent = i
			}
		}
		if parent < 0 {
			continue
		}
		t := o.targets[parent]
		candidate := snapTarget{
			HWND: t.HWND, Parent: t.HWND, PID: t.PID, Z: t.Z,
			AppName: t.AppName, ExePath: t.ExePath, Class: t.Class,
			Rect:    physToDip(phys, o.phys, scale),
			Phys:    phys,
			Element: true,
			Contour: true,
			Area:    float64(phys.Dx() * phys.Dy()),
		}
		dupe := false
		for i := range o.targets {
			if o.targets[i].Phys == phys {
				dupe = true
				break
			}
		}
		if !dupe {
			out = append(out, candidate)
		}
	}
	o.contours = out
	o.refreshTargets()
}

// nearRect reports whether two physical rectangles describe the same frame,
// allowing for DWM shadow/rounding differences.
func nearRect(a, b image.Rectangle, tolerance int) bool {
	return absInt(a.Min.X-b.Min.X) <= tolerance &&
		absInt(a.Min.Y-b.Min.Y) <= tolerance &&
		absInt(a.Max.X-b.Max.X) <= tolerance &&
		absInt(a.Max.Y-b.Max.Y) <= tolerance
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (o *overlay) drawModeBadge(p *ui.Painter, r ui.Rect) {
	label := o.shotMode.label()
	if o.shotMode == modeWindow || o.shotMode == modeMulti {
		label += " · Tab 切换 · 右键贴合"
	}
	if o.shotMode == modePolygon {
		label += " · 单击加点 · 右键/双击闭合"
	}
	layout := p.ShapeText(label, sty.Of(sty.FontSize(11), sty.TextColor(overlayWhite)), 500)
	x := (r.W - layout.Width) / 2
	y := float32(52)
	p.Fill(ui.Rect{X: x - 8, Y: y - 4, W: layout.Width + 16, H: layout.Height + 8},
		sty.RGBA(0, 0, 0, 0.55), 5)
	p.Text(layout, x, y, overlayWhite)
}

func (o *overlay) drawSnapTarget(p *ui.Painter) {
	if o.targetIdx < 0 || o.targetIdx >= len(o.targets) {
		return
	}
	t := o.targets[o.targetIdx]
	r := ui.Rect{X: float32(t.Rect.X), Y: float32(t.Rect.Y),
		W: float32(t.Rect.W), H: float32(t.Rect.H)}
	col := snapTargetColor(t)
	p.Border(r, col, 2, 0)
	if label := t.label(); label != "" {
		layout := p.ShapeText(label, sty.Of(sty.FontSize(11), sty.TextColor(overlayWhite)), 360)
		y := r.Y - layout.Height - 8
		if y < 2 {
			y = r.Y + 4
		}
		p.Fill(ui.Rect{X: r.X + 2, Y: y - 3, W: layout.Width + 10, H: layout.Height + 6},
			col, 4)
		p.Text(layout, r.X+6, y, overlayWhite)
	}
}

// snapTargetColor tells window, control and contour targets apart at a
// glance: the outline changing color as the pointer crosses into a control
// is the feedback that the hover actually latched onto something new.
func snapTargetColor(t snapTarget) sty.Color {
	switch {
	case t.Element:
		return sty.RGBA(255, 186, 48, 0.96)
	case t.Contour:
		return sty.RGBA(88, 214, 156, 0.95)
	default:
		return sty.RGBA(0, 170, 255, 0.95)
	}
}

// drawTargetCut lifts the hovered target out of the 45% dim layer so the
// window under the pointer pops, the way PixPin previews what a click takes.
// A target covering half the screen or more is left dimmed: lifting it would
// erase most of the dim layer and make the overlay look washed out.
func (o *overlay) drawTargetCut(p *ui.Painter, r ui.Rect) {
	t := o.targets[o.targetIdx]
	dst := ui.Rect{X: float32(t.Rect.X), Y: float32(t.Rect.Y),
		W: float32(t.Rect.W), H: float32(t.Rect.H)}
	if dst.W*dst.H >= r.W*r.H*0.5 {
		return
	}
	bw, bh := o.bmp.Size()
	if bw == 0 || bh == 0 || r.W <= 0 || r.H <= 0 {
		return
	}
	sx, sy := float64(bw)/float64(r.W), float64(bh)/float64(r.H)
	src := ui.Rect{
		X: float32(t.Rect.X * sx),
		Y: float32(t.Rect.Y * sy),
		W: float32(t.Rect.W * sx),
		H: float32(t.Rect.H * sy),
	}
	p.ImageRegion(o.bmp, src, dst)
}

func (o *overlay) drawPaths(p *ui.Painter) {
	if len(o.poly) > 0 {
		pts := append([]ui.Point(nil), o.poly...)
		if o.cursorValid {
			pts = append(pts, ui.Point{X: o.cursorX, Y: o.cursorY})
		}
		p.StrokePolyline(polyPoints(pts), 1.5, overlayAccent)
		if len(pts) >= 3 {
			path := new(ui.Path)
			path.MoveTo(pts[0].X, pts[0].Y)
			for _, pt := range pts[1:] {
				path.LineTo(pt.X, pt.Y)
			}
			path.Close()
			p.FillPath(path, sty.RGBA(0, 120, 215, 0.12))
		}
		for _, pt := range o.poly {
			p.Fill(ui.Rect{X: pt.X - 2, Y: pt.Y - 2, W: 4, H: 4}, overlayAccent, 2)
		}
	}
	if len(o.free) >= 2 {
		p.StrokePolyline(polyPoints(o.free), 1.5, overlayAccent)
	}
}

func (o *overlay) drawGuides(p *ui.Painter) {
	if o.guide == guideNone || o.sel.empty() {
		return
	}
	sel := o.sel
	line := sty.RGBA(255, 255, 255, 0.34)
	v := func(x float64) {
		p.Fill(ui.Rect{X: float32(x), Y: float32(sel.Y), W: 1, H: float32(sel.H)}, line, 0)
	}
	h := func(y float64) {
		p.Fill(ui.Rect{X: float32(sel.X), Y: float32(y), W: float32(sel.W), H: 1}, line, 0)
	}
	switch o.guide {
	case guideThirds:
		v(sel.X + sel.W/3)
		v(sel.X + sel.W*2/3)
		h(sel.Y + sel.H/3)
		h(sel.Y + sel.H*2/3)
	case guideCenter:
		v(sel.X + sel.W/2)
		h(sel.Y + sel.H/2)
	case guideGrid:
		for x := sel.X + 20; x < sel.X+sel.W; x += 20 {
			v(x)
		}
		for y := sel.Y + 20; y < sel.Y+sel.H; y += 20 {
			h(y)
		}
	}
}

// drawMagnifier paints a pixel-level loupe next to the cursor.
func (o *overlay) drawMagnifier(p *ui.Painter, r ui.Rect) {
	if !o.cursorValid || o.bmp == nil || o.ocrOn.Peek() || o.histPreview {
		return
	}
	const box = 112
	const cells = 13
	x := o.cursorX + 20
	y := o.cursorY + 20
	if x+box > r.W-8 {
		x = o.cursorX - box - 20
	}
	if y+box+30 > r.H-8 {
		y = o.cursorY - box - 30
	}
	x = max(8, min(x, r.W-box-8))
	y = max(8, min(y, r.H-box-30))

	bw, bh := o.bmp.Size()
	cx := int(float64(o.cursorX) * float64(bw) / float64(o.dipW))
	cy := int(float64(o.cursorY) * float64(bh) / float64(o.dipH))
	half := cells / 2
	sx := max(0, min(cx-half, bw-cells))
	sy := max(0, min(cy-half, bh-cells))
	src := ui.Rect{X: float32(sx), Y: float32(sy), W: cells, H: cells}
	dst := ui.Rect{X: x, Y: y, W: box, H: box}
	p.ImageRegion(o.bmp, src, dst)
	for i := 1; i < cells; i++ {
		off := float32(i) * box / cells
		p.Fill(ui.Rect{X: x + off, Y: y, W: 0.6, H: box}, sty.RGBA(255, 255, 255, 0.22), 0)
		p.Fill(ui.Rect{X: x, Y: y + off, W: box, H: 0.6}, sty.RGBA(255, 255, 255, 0.22), 0)
	}
	p.Border(dst, sty.RGBA(0, 0, 0, 0.8), 1, 2)
	mid := float32(box / 2)
	halfCells := float32(cells) / 2
	p.Fill(ui.Rect{X: x + mid - 0.5, Y: y, W: 1, H: box}, sty.RGBA(255, 90, 90, 0.75), 0)
	p.Fill(ui.Rect{X: x, Y: y + mid - 0.5, W: box, H: 1}, sty.RGBA(255, 90, 90, 0.75), 0)
	p.Border(ui.Rect{X: x + mid - halfCells, Y: y + mid - halfCells, W: cells, H: cells},
		sty.RGBA(255, 255, 255, 0.9), 1, 0)

	col := o.colorAt(o.cursorX, o.cursorY)
	pr := image.Pt(
		o.phys.Min.X+int(math.Round(float64(o.cursorX)*o.scaleX())),
		o.phys.Min.Y+int(math.Round(float64(o.cursorY)*o.scaleY())),
	)
	text := fmt.Sprintf("%s   %d,%d", formatColor(col, o.colorFmt), pr.X, pr.Y)
	layout := p.ShapeText(text, sty.Of(sty.FontSize(10), sty.TextColor(overlayWhite)), 260)
	ty := y + box + 4
	p.Fill(ui.Rect{X: x, Y: ty - 2, W: max(layout.Width+8, box), H: layout.Height + 5},
		sty.RGBA(0, 0, 0, 0.72), 3)
	p.Fill(ui.Rect{X: x + 4, Y: ty + 3, W: 9, H: 9}, sty.RGB(col.R, col.G, col.B), 2)
	p.Border(ui.Rect{X: x + 4, Y: ty + 3, W: 9, H: 9}, sty.RGBA(255, 255, 255, 0.7), 1, 2)
	p.Text(layout, x+17, ty, overlayWhite)
}

// ----- mode interactions -------------------------------------------------

// afterSelect runs once a fresh selection is complete.
func (o *overlay) afterSelect() {
	o.recordSelection()
	action := o.quickAction
	if action == "" && o.mgr != nil {
		action = o.mgr.opts.QuickAction
	}
	if altHeld() {
		action = "annotate"
	}
	switch action {
	case "copy":
		o.copy()
	case "pin":
		o.pin()
	case "save":
		o.save()
	case "ocr":
		o.runOCR(purposeOCR)
	}
}

func (o *overlay) recordSelection() {
	if o.mgr == nil || o.mgr.hist == nil || o.sel.empty() {
		return
	}
	app, title := o.sourceMeta()
	o.mgr.hist.addSelection(o.sel, o.phys, app, title)
	o.selHist = o.mgr.hist.selectionsFor(o.phys)
	o.selHistPos = len(o.selHist)
}

func (o *overlay) addShotHistory(img *image.RGBA) {
	if o.mgr == nil || o.mgr.hist == nil || img == nil {
		return
	}
	r, _ := o.cropRect()
	phys := image.Rect(
		o.phys.Min.X+r.Min.X, o.phys.Min.Y+r.Min.Y,
		o.phys.Min.X+r.Max.X, o.phys.Min.Y+r.Max.Y,
	)
	app, title := o.sourceMeta()
	o.mgr.hist.addShot(img, phys, app, title)
	o.histList = o.mgr.hist.shots()
}

// sourceMeta names the window the selection came from. Window snapping stores
// it directly; a freehand drag resolves the top-level window under its center.
func (o *overlay) sourceMeta() (app, title string) {
	t := o.selSource
	if t == nil {
		if len(o.targets) == 0 {
			o.refreshTargets()
		}
		cx := float32(o.sel.X + o.sel.W/2)
		cy := float32(o.sel.Y + o.sel.H/2)
		if idx := pickSnapTarget(o.targets, cx, cy); idx >= 0 {
			t = &o.targets[idx]
		}
	}
	if t == nil {
		return "", ""
	}
	return t.AppName, t.Title
}

func (o *overlay) toast(text string) {
	if o.mgr != nil {
		_ = o.mgr.send(proto.Msg{T: "toast", Text: text})
	}
}

func (o *overlay) pressSelectionMode(x, y float64) bool {
	pt := ui.Point{X: float32(x), Y: float32(y)}
	switch o.shotMode {
	case modePolygon:
		if len(o.poly) >= 3 {
			first := o.poly[0]
			if math.Hypot(float64(first.X-pt.X), float64(first.Y-pt.Y)) < 12 {
				o.finishPolygon()
				return true
			}
		}
		o.poly = append(o.poly, pt)
		o.canvas.Repaint()
		return true
	case modeWindow:
		idx := pickSnapAt(o.targets, o.targetIdx, pt.X, pt.Y)
		if idx < 0 {
			idx = o.targetIdx
		}
		if idx >= 0 && idx < len(o.targets) {
			o.sel = o.targets[idx].Rect
			src := o.targets[idx]
			o.selSource = &src
			o.syncSelection()
			o.afterSelect()
		}
		return true
	case modeMulti:
		idx := pickSnapTarget(o.targets, pt.X, pt.Y)
		if idx < 0 {
			return true
		}
		r := o.targets[idx].Rect
		if o.selSource == nil {
			src := o.targets[idx]
			o.selSource = &src
		}
		if o.sel.empty() {
			o.sel = r
		} else {
			o.sel = unionRect(o.sel, r)
		}
		o.syncSelection()
		return true
	case modeFree:
		o.freeing = true
		o.free = []ui.Point{pt}
		o.mode = dragSelect
		o.startX, o.startY = x, y
		o.sel = rectF{}
		o.selSource = nil
		o.annots = nil
		o.undo = nil
		o.redo = nil
		o.nextNumber = 1
		o.syncSelection()
		return true
	}
	return false
}

func (o *overlay) moveSelectionMode(x, y float64) bool {
	switch o.shotMode {
	case modePolygon:
		o.canvas.Repaint()
		return true
	case modeFree:
		if o.freeing {
			pt := ui.Point{X: float32(x), Y: float32(y)}
			if len(o.free) == 0 || math.Hypot(
				float64(pt.X-o.free[len(o.free)-1].X),
				float64(pt.Y-o.free[len(o.free)-1].Y)) >= 1 {
				o.free = append(o.free, pt)
			}
			if len(o.free) >= 2 {
				o.sel = clampRect(pathBounds(o.free), float64(o.dipW), float64(o.dipH))
			}
			o.syncSelection()
			return true
		}
	case modeWindow:
		if len(o.targets) == 0 {
			o.refreshTargets()
		}
		o.targetIdx = pickSnapAt(o.targets, o.targetIdx, float32(x), float32(y))
		o.canvas.Repaint()
		return true
	}
	return false
}

func (o *overlay) finishPolygon() {
	if len(o.poly) < 3 {
		o.poly = nil
		o.canvas.Repaint()
		return
	}
	o.sel = clampRect(pathBounds(o.poly), float64(o.dipW), float64(o.dipH))
	o.syncSelection()
	o.afterSelect()
	o.canvas.Repaint()
}

func (o *overlay) finishFree() {
	if len(o.free) < 3 {
		o.free = nil
		o.sel = rectF{}
		o.syncSelection()
		return
	}
	o.sel = clampRect(pathBounds(o.free), float64(o.dipW), float64(o.dipH))
	o.syncSelection()
	o.afterSelect()
	o.freeing = false
	o.canvas.Repaint()
}

func (o *overlay) rightClick(x, y float64) {
	switch o.shotMode {
	case modePolygon:
		o.finishPolygon()
		return
	case modeMulti:
		if !o.sel.empty() {
			o.syncSelection()
			o.afterSelect()
		}
		return
	}
	if len(o.targets) == 0 {
		o.refreshTargets()
	}
	idx := pickAnyTarget(o.targets, float32(x), float32(y))
	if idx < 0 {
		return
	}
	o.sel = o.targets[idx].Rect
	src := o.targets[idx]
	o.selSource = &src
	o.syncSelection()
}

func pathBounds(points []ui.Point) rectF {
	if len(points) == 0 {
		return rectF{}
	}
	minX, minY := float64(points[0].X), float64(points[0].Y)
	maxX, maxY := minX, minY
	for _, p := range points[1:] {
		minX = math.Min(minX, float64(p.X))
		minY = math.Min(minY, float64(p.Y))
		maxX = math.Max(maxX, float64(p.X))
		maxY = math.Max(maxY, float64(p.Y))
	}
	return rectF{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
}

func unionRect(a, b rectF) rectF {
	x0, y0 := math.Min(a.X, b.X), math.Min(a.Y, b.Y)
	x1 := math.Max(a.X+a.W, b.X+b.W)
	y1 := math.Max(a.Y+a.H, b.Y+b.H)
	return rectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// ----- history -----------------------------------------------------------

func (o *overlay) enterHistory(step int) {
	if o.mgr == nil || o.mgr.hist == nil {
		return
	}
	list := o.mgr.hist.shots()
	if len(list) == 0 {
		o.toast("暂无截图历史")
		return
	}
	o.histList = list
	idx := len(list) - 1
	if o.histPreview {
		idx = o.histIndex + step
	}
	idx = max(0, min(idx, len(list)-1))
	img, err := o.mgr.hist.loadShot(list[idx])
	if err != nil {
		o.toast("读取历史截图失败")
		return
	}
	o.histPreview = true
	o.histIndex = idx
	o.histImg = img
	o.histBmp = ui.NewBitmap(img)
	o.canvas.Repaint()
}

func (o *overlay) drawHistory(p *ui.Painter, r ui.Rect) {
	p.Fill(ui.Rect{W: r.W, H: r.H}, sty.RGBA(10, 11, 14, 1), 0)
	if o.histBmp != nil {
		iw, ih := o.histBmp.Size()
		if iw > 0 && ih > 0 {
			scale := math.Min(float64(r.W-48)/float64(iw), float64(r.H-90)/float64(ih))
			w, h := float32(float64(iw)*scale), float32(float64(ih)*scale)
			x, y := (r.W-w)/2, (r.H-h)/2
			p.ImageRegion(o.histBmp, ui.Rect{}, ui.Rect{X: x, Y: y, W: w, H: h})
			p.Border(ui.Rect{X: x, Y: y, W: w, H: h}, sty.RGBA(255, 255, 255, 0.35), 1, 0)
		}
	}
	label := fmt.Sprintf("历史截图 %d/%d · , / . 翻看 · Enter 复制 · Esc 返回",
		o.histIndex+1, len(o.histList))
	layout := p.ShapeText(label, sty.Of(sty.FontSize(12), sty.TextColor(overlayWhite)), 700)
	p.Fill(ui.Rect{X: (r.W-layout.Width)/2 - 10, Y: r.H - layout.Height - 28,
		W: layout.Width + 20, H: layout.Height + 10}, sty.RGBA(0, 0, 0, 0.7), 5)
	p.Text(layout, (r.W-layout.Width)/2, r.H-layout.Height-23, overlayWhite)
}

func (o *overlay) copyHistory() {
	if !o.histPreview || o.mgr == nil || o.mgr.hist == nil {
		return
	}
	img, err := o.mgr.hist.loadShot(historyShot{Path: o.histList[o.histIndex].Path})
	if err != nil {
		o.toast("读取历史截图失败")
		return
	}
	if err := writeImageToClipboard(img); err != nil {
		o.toast("复制失败")
		return
	}
	o.histPreview = false
	o.finish()
	if o.mgr.opts.AutoPaste {
		time.AfterFunc(120*time.Millisecond, sendCtrlV)
	}
}

func (o *overlay) recallSelection(back bool) {
	if o.mgr == nil || o.mgr.hist == nil {
		return
	}
	if len(o.selHist) == 0 {
		o.selHist = o.mgr.hist.selectionsFor(o.phys)
		o.selHistPos = len(o.selHist)
	}
	if len(o.selHist) == 0 {
		o.toast("暂无选区历史")
		return
	}
	if back {
		o.selHistPos = max(0, o.selHistPos-1)
	} else {
		o.selHistPos = min(len(o.selHist)-1, o.selHistPos+1)
	}
	r := o.selHist[o.selHistPos]
	o.sel = clampRect(rectF{X: r.X, Y: r.Y, W: r.W, H: r.H},
		float64(o.dipW), float64(o.dipH))
	o.syncSelection()
}

// ----- F5 live refresh ----------------------------------------------------

func (o *overlay) startRefresh() {
	if o.refreshing || o.histPreview {
		return
	}
	o.refreshing = true
	stop := make(chan struct{})
	o.refreshStop = stop
	go func() {
		t := time.NewTicker(90 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				sc, err := captureMonitor()
				if err != nil {
					continue
				}
				mygo.RunOnMain(func() {
					if o.closed || o.refreshStop != stop || sc.phys != o.phys {
						return
					}
					o.src = sc.img
					o.bmp = ui.NewBitmap(sc.img)
					o.canvas.Repaint()
				})
			}
		}
	}()
}

func (o *overlay) stopRefresh() {
	if !o.refreshing {
		return
	}
	o.refreshing = false
	if o.refreshStop != nil {
		close(o.refreshStop)
		o.refreshStop = nil
	}
	if sc, err := captureMonitor(); err == nil && sc.phys == o.phys {
		o.src = sc.img
		o.bmp = ui.NewBitmap(sc.img)
	}
	o.canvas.Repaint()
}

// ----- OCR / QR -----------------------------------------------------------

func (o *overlay) runOCR(purpose ocrPurpose) {
	if o.mgr == nil || o.sel.empty() {
		return
	}
	r, img := o.cropRect()
	if img == nil || r.Empty() {
		return
	}
	lang := ""
	if o.mgr.opts.OcrLang != "" {
		lang = o.mgr.opts.OcrLang
	}
	o.ocrPurpose = purpose
	o.mgr.requestOCR(img, purpose, lang)
	if purpose != purposeMosaic {
		o.toast("正在本地识别文字…")
	}
}

func (o *overlay) runQR() {
	if o.mgr == nil || o.sel.empty() {
		return
	}
	_, img := o.cropRect()
	if img == nil {
		return
	}
	o.ocrPurpose = purposeQR
	o.mgr.requestOCR(img, purposeQR, "")
	o.toast("正在识别二维码…")
}

func (o *overlay) applyOCRResult(msg proto.Msg, purpose ocrPurpose) {
	if msg.Error != "" {
		o.toast(msg.Error)
		o.ocrOn.Set(false)
		return
	}
	if purpose == purposeMosaic {
		o.addAutoMosaic(msg.Words)
		return
	}
	o.ocrTitle = "提取文字"
	o.ocrText.Set(msg.Text)
	o.ocrWarn = msg.Warn
	o.ocrErr = ""
	o.ocrURL = firstURL(msg.Text)
	o.ocrOn.Set(true)
	o.focusOCR()
}

func (o *overlay) applyQRResult(msg proto.Msg) {
	if msg.Error != "" {
		o.toast(msg.Error)
		return
	}
	o.ocrTitle = "二维码"
	o.ocrText.Set(msg.Text)
	o.ocrWarn = ""
	o.ocrErr = ""
	o.ocrURL = firstURL(msg.Text)
	o.ocrOn.Set(true)
	o.focusOCR()
}

var sensitiveWord = regexp.MustCompile(`(?i)(1[3-9]\d{9}|[\w.+-]+@[\w-]+\.[\w.]+|https?://\S+|\b\d{1,3}(\.\d{1,3}){3}\b|@[\w\p{Han}-]+)`)

// addAutoMosaic covers OCR words that look like phone numbers, emails, URLs,
// IPs or @handles. It stays local: the words came from Windows.Media.Ocr.
func (o *overlay) addAutoMosaic(words []proto.OcrWord) {
	if len(words) == 0 {
		o.toast("未识别到可自动打码的内容")
		return
	}
	o.ocrWords = append([]proto.OcrWord(nil), words...)
	o.ocrSel = o.sel
	matched := map[string]bool{}
	for _, w := range words {
		if sensitiveWord.MatchString(w.Text) {
			matched[normalizeMosaic(w.Text)] = true
		}
	}
	var marks []annotation
	var synced int
	for _, w := range words {
		norm := normalizeMosaic(w.Text)
		hit := sensitiveWord.MatchString(w.Text)
		if !hit && o.mosaicSync {
			for m := range matched {
				if m != "" && (norm == m || similarMosaic(norm, m)) {
					hit = true
					synced++
					break
				}
			}
		}
		if !hit {
			continue
		}
		marks = append(marks, o.wordMosaic(w))
	}
	if len(marks) == 0 {
		o.toast("未自动命中，点击识别文字可补加打码")
		return
	}
	o.pushUndo()
	o.annots = append(o.annots, marks...)
	o.canvas.Repaint()
	if synced > 0 {
		o.toast(fmt.Sprintf("已自动打码 %d 处（同内容同步 %d 处），点击文字可补加", len(marks), synced))
	} else {
		o.toast(fmt.Sprintf("已自动打码 %d 处，点击文字可补加", len(marks)))
	}
}

// wordRect converts an OCR word box (screenshot pixels) into DIP coordinates.
func (o *overlay) wordRect(w proto.OcrWord) rectF {
	sx, sy := o.scaleX(), o.scaleY()
	x0 := o.sel.X + float64(w.X)/sx
	y0 := o.sel.Y + float64(w.Y)/sy
	return rectF{X: x0, Y: y0, W: float64(w.W) / sx, H: float64(w.H) / sy}
}

func (o *overlay) wordMosaic(w proto.OcrWord) annotation {
	const pad = 2.0
	r := o.wordRect(w)
	return annotation{
		kind: toolMosaic,
		a:    ui.Point{X: float32(r.X - pad), Y: float32(r.Y - pad)},
		b:    ui.Point{X: float32(r.X + r.W + pad), Y: float32(r.Y + r.H + pad)},
	}
}

func (o *overlay) hasMosaic(r rectF) bool {
	cx, cy := r.X+r.W/2, r.Y+r.H/2
	for _, a := range o.annots {
		if a.kind != toolMosaic {
			continue
		}
		b := annotationRect(a)
		if math.Abs(b.X+b.W/2-cx) < 4 && math.Abs(b.Y+b.H/2-cy) < 4 {
			return true
		}
	}
	return false
}

// addMosaicAt masks the OCR word under pt and every similar occurrence, which
// is how a nickname gets the same treatment as a phone number.
func (o *overlay) addMosaicAt(pt ui.Point) bool {
	for _, w := range o.ocrWords {
		r := o.wordRect(w)
		if float64(pt.X) < r.X || float64(pt.X) > r.X+r.W ||
			float64(pt.Y) < r.Y || float64(pt.Y) > r.Y+r.H {
			continue
		}
		norm := normalizeMosaic(w.Text)
		if norm == "" {
			return true
		}
		var marks []annotation
		for _, cand := range o.ocrWords {
			c := normalizeMosaic(cand.Text)
			if c != norm && !similarMosaic(c, norm) {
				continue
			}
			if o.hasMosaic(o.wordRect(cand)) {
				continue
			}
			marks = append(marks, o.wordMosaic(cand))
		}
		if len(marks) == 0 {
			o.toast("该内容已打码")
			return true
		}
		o.pushUndo()
		o.annots = append(o.annots, marks...)
		o.canvas.Repaint()
		o.toast(fmt.Sprintf("已打码 %d 处（同内容同步）", len(marks)))
		return true
	}
	return false
}

func normalizeMosaic(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), ""))
}

// similarMosaic catches OCR variants of the same handle (one changed
// character); it is deliberately cheap and only runs over the matched set.
func similarMosaic(a, b string) bool {
	ra, rb := []rune(a), []rune(b)
	if len(ra) < 4 || len(rb) < 4 || absInt(len(ra)-len(rb)) > 1 {
		return false
	}
	if len(ra) > len(rb) {
		ra, rb = rb, ra
	}
	diff, i, j := 0, 0, 0
	for i < len(ra) && j < len(rb) {
		if ra[i] == rb[j] {
			i++
			j++
			continue
		}
		diff++
		if diff > 1 {
			return false
		}
		if len(ra) == len(rb) {
			i++
			j++
		} else {
			j++
		}
	}
	return diff <= 1
}

func firstURL(text string) string {
	re := regexp.MustCompile(`https?://[^\s]+`)
	return re.FindString(text)
}

func (o *overlay) focusOCR() {
	time.AfterFunc(20*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			if !o.closed && o.ocrArea != nil && o.ocrOn.Peek() {
				o.ocrArea.Focus()
			}
		})
	})
}

func textBtn(label string, fn func()) {
	b := ui.Text(label).
		Style(sty.PaddingX(10), sty.PaddingY(5), sty.Radius(5),
			sty.FontSize(12), sty.TextColor(sty.RGB(32, 34, 40)),
			sty.Background(sty.RGB(235, 236, 240)),
			sty.Hover(sty.Background(sty.RGB(224, 226, 232))),
			sty.Cursor(sty.CursorPointer), uimotion.Colors())
	b.OnClick(fn)
}

func (o *overlay) ocrCard() {
	w := float32(560)
	h := float32(360)
	if o.dipW < w+40 {
		w = o.dipW - 40
	}
	if o.dipH < h+40 {
		h = o.dipH - 40
	}
	x := (o.dipW - w) / 2
	y := (o.dipH - h) / 2
	card := ui.Column().
		Style(sty.Position(sty.Absolute), sty.Left(x), sty.Top(y),
			sty.Width(w), sty.Height(h), sty.Padding(14, 16, 12, 16),
			sty.Gap(8), sty.Radius(12), sty.Background(sty.RGB(250, 250, 252)),
			sty.BorderWidth(1), sty.BorderColor(sty.RGBA(0, 0, 0, 0.15)),
			sty.Shadow(sty.BoxShadow{Y: 10, Blur: 28, Color: sty.RGBA(0, 0, 0, 0.30)}))
	card.Children(func() {
		ui.Row().Style(sty.Width(sty.Fill), sty.Gap(8), sty.Align(sty.Center)).Children(func() {
			ui.Text(o.ocrTitle).Style(sty.FontSize(15), sty.FontWeight(600),
				sty.TextColor(sty.RGB(28, 30, 36)))
			ui.Text("本机识别，不上传").Style(sty.FontSize(10), sty.TextColor(sty.RGB(120, 124, 134)))
			ui.Box().Style(sty.Grow(1))
			ui.Text("✕").Style(sty.FontSize(15), sty.TextColor(sty.RGB(90, 94, 104)),
				sty.Padding(4, 4, 4, 4), sty.Radius(4),
				sty.Hover(sty.Background(sty.RGBA(0, 0, 0, 0.06))),
				sty.Cursor(sty.CursorPointer), uimotion.Colors()).OnClick(o.closeOCR)
		})
		if o.ocrWarn != "" {
			ui.Text(o.ocrWarn).Style(sty.FontSize(11), sty.TextColor(sty.RGB(176, 112, 12)))
		}
		area := ui.TextArea(o.ocrText)
		area.Style(sty.Width(sty.Fill), sty.Grow(1), sty.MinHeight(120),
			sty.Padding(8, 10, 8, 10), sty.Radius(6),
			sty.Background(sty.RGB(255, 255, 255)),
			sty.BorderWidth(1), sty.BorderColor(sty.RGBA(0, 0, 0, 0.14)),
			sty.FontSize(13), sty.TextColor(sty.RGB(28, 30, 36)))
		area.Placeholder("识别结果为空时可手动输入…")
		area.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape {
				o.closeOCR()
				return true
			}
			return false
		})
		o.ocrArea = area
		ui.Row().Style(sty.Width(sty.Fill), sty.Gap(8), sty.Align(sty.Center)).Children(func() {
			textBtn("复制全部 (Shift+C)", o.copyOCR)
			if o.ocrURL != "" {
				textBtn("打开网址", func() {
					_ = o.mgr.send(proto.Msg{T: "open_url", Q: o.ocrURL})
				})
			}
			ui.Box().Style(sty.Grow(1))
			ui.Text("可直接编辑，再复制").Style(sty.FontSize(11), sty.TextColor(sty.RGB(120, 124, 134)))
		})
	})
}

func (o *overlay) copyOCR() {
	text := strings.TrimSpace(o.ocrText.Peek())
	if text == "" {
		return
	}
	if err := writeTextToClipboard(text); err != nil {
		o.toast("复制失败")
		return
	}
	o.toast("已复制识别文字")
}

func (o *overlay) closeOCR() {
	o.ocrOn.Set(false)
	o.ocrArea = nil
	o.focusCanvas()
	o.canvas.Repaint()
}

// ----- copy / save / tools ------------------------------------------------

func (o *overlay) copyColor() {
	if !o.cursorValid {
		return
	}
	text := formatColor(o.colorAt(o.cursorX, o.cursorY), o.colorFmt)
	if err := writeTextToClipboard(text); err != nil {
		o.toast("复制颜色失败")
		return
	}
	o.toast("已复制 " + text)
}

func (o *overlay) copyCoords() {
	if !o.cursorValid {
		return
	}
	pr := image.Pt(
		o.phys.Min.X+int(math.Round(float64(o.cursorX)*o.scaleX())),
		o.phys.Min.Y+int(math.Round(float64(o.cursorY)*o.scaleY())),
	)
	text := fmt.Sprintf("%d,%d", pr.X, pr.Y)
	if err := writeTextToClipboard(text); err != nil {
		o.toast("复制坐标失败")
		return
	}
	o.toast("已复制 " + text)
}

func (o *overlay) save() {
	if o.sel.empty() {
		return
	}
	_, img := o.renderSelection()
	if img == nil {
		return
	}
	dir := defaultShotDir()
	if o.mgr != nil && o.mgr.opts.DataDir != "" {
		dir = o.mgr.opts.DataDir
	}
	path, err := savePNG(dir, img)
	if err != nil {
		o.toast(err.Error())
		return
	}
	o.addShotHistory(img)
	o.toast("已保存 " + path)
	o.finish()
}

// savePNG writes one screenshot under <dir>/screenshots with a timestamp name.
func savePNG(dir string, img *image.RGBA) (string, error) {
	dir = filepath.Join(dir, "screenshots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("无法创建截图目录")
	}
	name := "winpaste-" + strconv.FormatInt(time.Now().UnixMilli(), 10) + ".png"
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		return "", fmt.Errorf("保存失败")
	}
	err = encodePNG(f, img)
	_ = f.Close()
	if err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("保存失败")
	}
	return path, nil
}

func (o *overlay) clearAnnotations() {
	if len(o.annots) == 0 {
		return
	}
	o.pushUndo()
	o.annots = nil
	o.nextNumber = 1
	o.canvas.Repaint()
}

func (o *overlay) selectAll() {
	if o.sel.W == float64(o.dipW) && o.sel.H == float64(o.dipH) {
		if o.mgr != nil {
			o.mgr.CaptureAll()
		}
		return
	}
	o.sel = rectF{X: 0, Y: 0, W: float64(o.dipW), H: float64(o.dipH)}
	o.syncSelection()
}

func (o *overlay) cycleSnap() {
	if len(o.targets) == 0 {
		o.refreshTargets()
	}
	x, y := o.cursorX, o.cursorY
	if !o.cursorValid {
		if o.hasSel.Peek() {
			x = float32(o.sel.X + o.sel.W/2)
			y = float32(o.sel.Y + o.sel.H/2)
		} else {
			x, y = o.dipW/2, o.dipH/2
		}
	}
	o.targetIdx = nextUnderPoint(o.targets, o.targetIdx, x, y)
	if o.targetIdx >= 0 && o.targetIdx < len(o.targets) {
		o.sel = o.targets[o.targetIdx].Rect
		src := o.targets[o.targetIdx]
		o.selSource = &src
		o.syncSelection()
	}
	o.canvas.Repaint()
}

func isDigitKey(k ui.Key) bool { return k >= ui.Key0 && k <= ui.Key9 }
func digitValue(k ui.Key) int  { return int(k - ui.Key0) }

// handleKey is the overlay's single keyboard dispatcher.
func (o *overlay) handleKey(k ui.KeyEvent) bool {
	o.ensureUI()
	if o.long != nil {
		return o.handleLongKey(k)
	}
	if o.ocrOn.Peek() {
		if k.Key == ui.KeyEscape {
			o.closeOCR()
			return true
		}
		if k.Mods&ui.Shift != 0 && k.Key == ui.KeyC {
			o.copyOCR()
			return true
		}
		return false
	}
	if o.histPreview {
		switch k.Key {
		case ui.KeyEscape:
			o.histPreview = false
			o.histImg = nil
			o.histBmp = nil
			o.canvas.Repaint()
		case ui.KeyEnter:
			o.copyHistory()
		case ui.KeyComma:
			o.enterHistory(-1)
		case ui.KeyPeriod:
			o.enterHistory(1)
		}
		return true
	}
	if o.editOn.Peek() {
		return false
	}

	ctrl := k.Mods&ui.Ctrl != 0
	shift := k.Mods&ui.Shift != 0
	alt := k.Mods&ui.Alt != 0

	if k.Key == ui.KeyDelete && o.selAnnot >= 0 && o.selAnnot < len(o.annots) {
		o.pushUndo()
		o.annots = append(o.annots[:o.selAnnot], o.annots[o.selAnnot+1:]...)
		o.nextNumber = renumber(o.annots)
		o.selAnnot = -1
		o.canvas.Repaint()
		return true
	}

	if alt && k.Key == ui.KeyC {
		o.copyCoords()
		return true
	}
	if alt && k.Key == ui.KeyW {
		o.pinLiveWindow()
		return true
	}
	if alt && k.Key == ui.KeyO {
		o.textOutline = !o.textOutline
		o.toast("文字描边：" + onOff(o.textOutline))
		return true
	}
	if alt && k.Key == ui.KeyF {
		o.cycleTextFamily()
		return true
	}
	if alt && k.Key == ui.KeyZ {
		o.cycleWaterColor()
		return true
	}
	if alt && k.Key == ui.KeyX {
		o.cycleMarkColor()
		return true
	}
	if alt && (k.Key == ui.KeyUp || k.Key == ui.KeyDown) {
		step := 0.05
		if k.Key == ui.KeyDown {
			step = -0.05
		}
		if o.curTool() == toolSpotlight || o.selectedSpotlight() != nil {
			o.adjustSpotAlpha(step)
		} else {
			o.adjustWaterAlpha(step)
		}
		return true
	}
	if alt && k.Key == ui.KeyB {
		o.cycleTextBackground()
		return true
	}
	if alt && (k.Key == ui.KeyLeft || k.Key == ui.KeyRight) {
		step := 1
		if k.Key == ui.KeyLeft {
			step = -1
		}
		o.moveActiveTool(step)
		return true
	}
	if ctrl {
		switch k.Key {
		case ui.KeyTab:
			o.cycleMode()
			return true
		case ui.KeyA:
			o.selectAll()
			return true
		case ui.KeyS:
			o.save()
			return true
		case ui.KeyC:
			o.copy()
			return true
		case ui.KeyP, ui.KeyT:
			o.pin()
			return true
		case ui.KeyR:
			o.record()
			return true
		case ui.KeyO:
			o.runOCR(purposeOCR)
			return true
		case ui.KeyZ:
			if shift {
				o.clearAnnotations()
			} else {
				o.undoLast()
			}
			return true
		case ui.KeyY:
			o.redoLast()
			return true
		case ui.KeyB:
			o.textBold = !o.textBold
			o.toast("文字粗体：" + onOff(o.textBold))
			return true
		case ui.KeyI:
			o.textItalic = !o.textItalic
			o.toast("文字斜体：" + onOff(o.textItalic))
			return true
		case ui.KeyUp:
			if o.curTool() == toolMagnifier || (o.selAnnot >= 0 && o.selAnnot < len(o.annots) && o.annots[o.selAnnot].kind == toolMagnifier) {
				o.adjustZoomFactor(0.2)
			} else if o.curTool() == toolWatermark || o.selectedWatermark() != nil {
				o.adjustWaterSize(2)
			} else {
				o.textSize = clampFloat(o.textSize+2, 8, 96)
				o.toast("字号 " + itoa(int(o.textSize)))
			}
			return true
		case ui.KeyDown:
			if o.curTool() == toolMagnifier || (o.selAnnot >= 0 && o.selAnnot < len(o.annots) && o.annots[o.selAnnot].kind == toolMagnifier) {
				o.adjustZoomFactor(-0.2)
			} else if o.curTool() == toolWatermark || o.selectedWatermark() != nil {
				o.adjustWaterSize(-2)
			} else {
				o.textSize = clampFloat(o.textSize-2, 8, 96)
				o.toast("字号 " + itoa(int(o.textSize)))
			}
			return true
		}
		return false
	}

	if shift {
		if isDigitKey(k.Key) {
			switch digitValue(k.Key) {
			case 1:
				o.setTool(toolRect)
			case 2:
				o.setTool(toolPolyline)
			case 3:
				o.setTool(toolArrow)
			case 4:
				o.setTool(toolNumber)
			case 5:
				o.setTool(toolPen)
			case 6:
				o.setTool(toolHighlighter)
			case 7:
				o.setTool(toolMosaic)
			case 8:
				o.setTool(toolText)
			case 9:
				o.setTool(toolEraser)
			case 0:
				o.setTool(toolSpotlight)
			}
			return true
		}
		switch k.Key {
		case ui.KeyL:
			o.startLongAxis(true)
			return true
		case ui.KeyC:
			o.colorFmt = o.colorFmt.next()
			o.updateInfo()
			return true
		case ui.KeyMinus:
			o.setTool(toolWatermark)
			return true
		case ui.KeyEqual:
			o.setTool(toolMagnifier)
			return true
		case ui.KeyBracketLeft:
			o.runOCR(purposeMosaic)
			return true
		case ui.KeyR:
			o.recallSelection(false)
			return true
		case ui.KeyW, ui.KeyA, ui.KeyS, ui.KeyD:
			o.moveCursorKey(k.Key, 10)
			return true
		case ui.KeyLeft, ui.KeyRight, ui.KeyUp, ui.KeyDown:
			if o.hasSel.Peek() {
				o.nudge(k, 1)
				return true
			}
		}
		return false
	}

	switch k.Key {
	case ui.KeyEscape:
		if len(o.poly) > 0 {
			o.poly = nil
			o.canvas.Repaint()
			return true
		}
		if o.draft != nil {
			o.draft = nil
			o.canvas.Repaint()
			return true
		}
		if o.hasSel.Peek() && o.curTool() != toolRect {
			o.setTool(toolRect)
			return true
		}
		o.finish()
		return true
	case ui.KeyEnter:
		if len(o.poly) > 0 {
			o.finishPolygon()
			return true
		}
		if o.draft != nil {
			o.commitDraft()
			return true
		}
		if o.recordMode {
			o.record()
		} else {
			o.copy()
		}
		return true
	case ui.KeyF5:
		o.startRefresh()
		return true
	case ui.KeyTab:
		o.cycleSnap()
		return true
	case ui.KeyComma:
		o.enterHistory(-1)
		return true
	case ui.KeyPeriod:
		o.enterHistory(1)
		return true
	case ui.KeyQ:
		o.runQR()
		return true
	case ui.KeyZ:
		o.cycleToolStyle()
		return true
	case ui.Key0:
		if o.curTool() == toolNumber {
			o.nextNumber = 0
			o.toast("序号从现在开始：0")
			return true
		}
		return false
	case ui.KeyC:
		o.copyColor()
		return true
	case ui.KeyX:
		o.colorFmt = o.colorFmt.next()
		o.updateInfo()
		return true
	case ui.KeyG:
		o.record()
		return true
	case ui.KeyL:
		o.startLong()
		return true
	case ui.KeyLeft, ui.KeyRight, ui.KeyUp, ui.KeyDown:
		if o.hasSel.Peek() {
			o.nudge(k, 0)
		} else {
			o.moveCursorKey(k.Key, 1)
		}
		return true
	case ui.KeyW, ui.KeyA, ui.KeyS, ui.KeyD:
		o.moveCursorKey(k.Key, 1)
		return true
	case ui.Key3:
		o.guide = guideThirds
		o.canvas.Repaint()
		return true
	case ui.Key4:
		o.guide = guideCenter
		o.canvas.Repaint()
		return true
	case ui.Key5:
		o.guide = guideGrid
		o.canvas.Repaint()
		return true
	case ui.KeyR:
		if !o.hasSel.Peek() {
			o.recallSelection(true)
			return true
		}
	default:
		return false
	}
	return true
}

func (o *overlay) keyUp(k ui.KeyEvent) bool {
	if k.Key == ui.KeyF5 {
		o.stopRefresh()
		return true
	}
	return false
}

func (o *overlay) nudge(k ui.KeyEvent, extra float64) {
	step := 1 / math.Max(o.scaleX(), 0.1)
	if extra > 0 {
		step = extra / math.Max(o.scaleX(), 0.1)
	}
	if extra == 1 {
		step = 10 / math.Max(o.scaleX(), 0.1)
	}
	next, ok := nudgeSelection(o.sel, k.Key, k.Mods, step, float64(o.dipW), float64(o.dipH))
	if !ok {
		return
	}
	// Annotations move with the selection when the whole rect moves.
	dx := next.X - o.sel.X
	dy := next.Y - o.sel.Y
	if k.Mods&(ui.Ctrl|ui.Shift) == 0 {
		o.annots = translateAnnotations(o.annots, float32(dx), float32(dy))
	}
	o.sel = next
	o.syncSelection()
}

func (o *overlay) moveCursorKey(key ui.Key, step int) {
	dx, dy := 0, 0
	switch key {
	case ui.KeyW:
		dy = -step
	case ui.KeyS:
		dy = step
	case ui.KeyA:
		dx = -step
	case ui.KeyD:
		dx = step
	case ui.KeyLeft:
		dx = -step
	case ui.KeyRight:
		dx = step
	case ui.KeyUp:
		dy = -step
	case ui.KeyDown:
		dy = step
	}
	if dx == 0 && dy == 0 {
		return
	}
	moveSystemCursor(dx, dy)
	o.cursorX = float32(max(0, min(float64(o.cursorX)+float64(dx)/math.Max(o.scaleX(), 0.1), float64(o.dipW))))
	o.cursorY = float32(max(0, min(float64(o.cursorY)+float64(dy)/math.Max(o.scaleY(), 0.1), float64(o.dipH))))
	o.cursorValid = true
	o.updateInfo()
	o.canvas.Repaint()
}
