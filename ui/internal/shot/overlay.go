//go:build !noscreencapture

package shot

import (
	"fmt"
	"image"
	"image/color"
	"log"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
	"github.com/winpaste/ui/internal/rec"
	"github.com/winpaste/ui/internal/uimotion"
)

var (
	overlayAccent = sty.RGB(0, 150, 255)
	overlayWhite  = sty.RGB(255, 255, 255)

	toolbarBg       = sty.RGB(252, 252, 252)
	toolbarBorder   = sty.RGBA(0, 0, 0, 0.10)
	toolbarInk      = sty.RGB(70, 74, 82)
	toolbarActiveBg = sty.RGBA(0, 120, 212, 0.12)
	toolbarActiveFg = sty.RGB(0, 112, 200)
	toolbarHoverBg  = sty.RGBA(0, 0, 0, 0.06)
)

const (
	toolbarW = 664
	toolbarH = 40
)

type overlay struct {
	mgr *Manager
	win *mygo.Window

	src  *image.RGBA
	bmp  *ui.Bitmap
	phys image.Rectangle

	canvas ui.Element
	dipW   float32
	dipH   float32

	sel    rectF
	startX float64
	startY float64
	mode   dragMode

	resizeIdx   int
	resizeStart rectF
	moveStart   rectF
	moveAnnots  []annotation
	moveUndo    [][]annotation
	moveRedo    [][]annotation
	moveEditAt  ui.Point

	hasSel *ui.Signal[bool]
	toolX  *ui.Signal[float32]
	toolY  *ui.Signal[float32]

	toolSig *ui.Signal[toolKind]

	annots     []annotation
	undo       [][]annotation
	redo       [][]annotation
	draft      *annotation
	nextNumber int

	editOn    *ui.Signal[bool]
	editVal   *ui.Signal[string]
	editInput *ui.TextInputElement
	editAt    ui.Point
	editKind  toolKind
	editAnnot int

	// Text / arrow / watermark style defaults live across marks.
	textSize    float64
	textBold    bool
	textItalic  bool
	textOutline bool
	textFamily  string
	textBG      color.RGBA
	arrowStyle  int
	waterStyle  int
	waterSize   float64
	waterAlpha  float64
	waterColor  color.RGBA
	markInk     color.RGBA
	spotStyle   int
	spotAlpha   float64
	zoomStyle   int
	zoomFactor  float64
	mosaicSync  bool
	toolOrder   []toolKind
	toolHidden  map[toolKind]*ui.Signal[bool]
	dragTool    toolKind
	dragToolIdx int

	recordMode bool
	closed     bool

	// Screenshot modes: rect / freehand / polygon / window / multi-window.
	shotMode  shotMode
	targets   []snapTarget
	targetIdx int
	// pressTarget is the hover target at the moment a selection began, so a
	// plain click captures exactly what the blue/amber outline showed.
	pressTarget int
	selSource   *snapTarget
	contours    []snapTarget
	scanned     bool
	long        *longSession
	longBmp     *ui.Bitmap
	longDrag    int
	selAnnot    int
	annotStart  annotation
	annotMoved  bool
	lastMods    ui.Modifiers
	stroke      float64
	poly        []ui.Point
	free        []ui.Point
	freeing     bool

	// Magnifier and the pixel picker.
	cursorX, cursorY float32
	cursorValid      bool
	colorFmt         colorFormat
	colorSig         *ui.Signal[string]
	guide            guideMode

	// Size inputs and ratio lock, px or DIP.
	sizeW       *ui.Signal[string]
	sizeH       *ui.Signal[string]
	unitPX      *ui.Signal[bool]
	ratioLock   *ui.Signal[bool]
	infoSig     *ui.Signal[string]
	sizeEditing bool
	quickAction string
	exportPad   float64

	// Hold F5 to watch live, release to take the frame.
	refreshStop chan struct{}
	refreshing  bool

	// , / . browse recent screenshots; R / Shift+R recall selections.
	histPreview bool
	histIndex   int
	histImg     *image.RGBA
	histBmp     *ui.Bitmap

	// Hover element hit-testing through the engine's UI Automation bridge.
	// Requests are throttled and the latest seq wins, so a slow app can
	// never resurrect an element the pointer already left.
	uiaSeq     int
	uiaAt      time.Time
	uiaTimer   *time.Timer
	histList   []historyShot
	selHist    []selectionRecord
	selHistPos int

	// OCR / QR result card.
	ocrOn      *ui.Signal[bool]
	ocrText    *ui.Signal[string]
	ocrTitle   string
	ocrWarn    string
	ocrErr     string
	ocrPurpose ocrPurpose
	ocrWords   []proto.OcrWord
	ocrSel     rectF
	ocrURL     string
	ocrArea    *ui.TextAreaElement
}

func (m *Manager) showOverlay(sc *screenShot, recordMode bool, mode string) {
	o := &overlay{
		mgr:         m,
		src:         sc.img,
		bmp:         ui.NewBitmap(sc.img),
		phys:        sc.phys,
		dipW:        float32(sc.phys.Dx()),
		dipH:        float32(sc.phys.Dy()),
		hasSel:      ui.NewSignal(false),
		toolX:       ui.NewSignal(float32(0)),
		toolY:       ui.NewSignal(float32(0)),
		toolSig:     ui.NewSignal(toolRect),
		editOn:      ui.NewSignal(false),
		editVal:     ui.NewSignal(""),
		nextNumber:  1,
		recordMode:  recordMode,
		quickAction: mode,
		selAnnot:    -1,
		editAnnot:   -1,
		textSize:    textFontSize,
		textFamily:  defaultTextFamily,
		waterSize:   22,
		waterAlpha:  0.62,
		waterColor:  color.RGBA{255, 255, 255, 255},
		markInk:     color.RGBA{229, 72, 77, 255},
		spotAlpha:   0.62,
		zoomFactor:  2.4,
		mosaicSync:  true,
	}
	o.ensureUI()
	o.toolOrder = append([]toolKind(nil), m.opts.ToolOrder...)
	if len(o.toolOrder) == 0 {
		o.toolOrder = defaultToolOrder()
	}
	o.toolHidden = map[toolKind]*ui.Signal[bool]{}
	for _, k := range o.toolOrder {
		o.toolHidden[k] = ui.NewSignal(false)
	}
	for _, k := range m.opts.HiddenTools {
		if sig := o.toolHidden[k]; sig != nil {
			sig.Set(true)
		}
	}
	o.histList = m.hist.shots()
	o.selHist = m.hist.selectionsFor(sc.phys)
	o.selHistPos = len(o.selHist)
	m.overlay = o

	o.win = mygo.NewWindow(mygo.WindowOptions{
		Title:           "WinPaste 截图",
		Width:           sc.phys.Dx(),
		Height:          sc.phys.Dy(),
		Hidden:          true,
		Frameless:       true,
		Transparent:     false,
		Panel:           true,
		AlwaysOnTop:     true,
		SkipTaskbar:     true,
		DisableResize:   true,
		DisableMove:     true,
		DisableMinimize: true,
		DisableMaximize: true,
		DisableShadow:   true,
		CornerRadius:    0,
		Content:         ui.View(o.view),
	})
	o.win.OnClose(func(e *mygo.CloseEvent) {
		e.PreventDefault()
		o.finish()
	})
	setWindowPhysical(o.win.NativeHandle(), sc.phys)
	o.win.Show()
	o.win.Focus()
	// The first key after mapping can be swallowed while Windows activates the
	// window; ask for focus once more, as the clipboard panel does.
	time.AfterFunc(30*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			if o.win != nil && !o.closed {
				o.win.Focus()
				o.canvas.Focus()
			}
		})
	})
	if w, h := o.win.Size(); w > 0 && h > 0 {
		o.setSize(float32(w), float32(h))
	}
	// Seed the cursor from Win32: the pointer is already parked somewhere
	// when the overlay maps, and no move event arrives until the user
	// wiggles the mouse. Without this the first window outline is missing.
	o.seedCursor()
	// Populate window targets immediately: contour detection runs in the
	// background and must not delay hover snapping on the first frame.
	o.refreshTargets()
	o.startContourScan()
	o.scheduleUia()
}

func (o *overlay) setSize(w, h float32) {
	if w == o.dipW && h == o.dipH {
		return
	}
	o.dipW, o.dipH = w, h
	if o.hasSel.Peek() {
		x, y := toolbarPos(o.sel, float64(w), float64(h), toolbarW, toolbarH)
		o.toolX.Set(x)
		o.toolY.Set(y)
	}
}

func (o *overlay) view() {
	o.ensureUI()
	root := ui.Box().
		Style(sty.Width(sty.Fill), sty.Height(sty.Fill)).
		Focusable().
		OnKey(o.handleKey).
		OnKeyUp(o.keyUp).
		OnScroll(o.onScroll)
	root.Children(func() {
		o.canvas = ui.Box().
			Style(sty.Position(sty.Absolute), sty.Left(0), sty.Top(0),
				sty.Width(sty.Fill), sty.Height(sty.Fill),
				sty.Cursor(sty.CursorCrosshair)).
			Focusable().
			OnPointer(o.pointer).
			OnPointerMove(func(x, y float32) { o.hoverPointer(float64(x), float64(y)) }).
			Draw(o.draw)
		ui.Show(o.hasSel, o.toolbar)
		ui.Show(o.hasSel, o.infoBar)
		ui.Show(o.editOn, o.textEditor)
		ui.Show(o.ocrOn, o.ocrCard)
	})
}

func (o *overlay) pointer(ev ui.PointerEvent) {
	if o.closed {
		return
	}
	x, y := float64(ev.X), float64(ev.Y)
	o.setCursor(ev.X, ev.Y)
	if o.long != nil && ev.Button == 0 {
		if o.longPointer(x, y, ev.Kind, ev.Clicks) {
			return
		}
	}
	if ev.Button == 1 {
		if ev.Kind == ui.PointerPress {
			o.rightClick(x, y)
		}
		return
	}
	if ev.Button != 0 {
		return
	}
	switch ev.Kind {
	case ui.PointerPress:
		if o.histPreview {
			o.histPreview = false
			o.histBmp = nil
			o.canvas.Repaint()
			return
		}
		if o.ocrOn.Peek() {
			return
		}
		if ev.Clicks >= 2 && o.shotMode == modePolygon {
			o.finishPolygon()
			return
		}
		if ev.Clicks >= 2 {
			if idx := hitAnnotationIndex(o.annots, ui.Point{X: ev.X, Y: ev.Y}); idx >= 0 {
				kind := o.annots[idx].kind
				if kind == toolArrow || kind == toolNumber || kind == toolText || kind == toolWatermark {
					o.selAnnot = idx
					o.beginEditAnnot(idx)
					return
				}
			}
		}
		if o.shotMode == modePolygon || o.shotMode == modeMulti {
			if o.pressSelectionMode(x, y) {
				return
			}
		}
		o.commitText()
		o.lastMods = ev.Mods
		o.startPointer(x, y)
	case ui.PointerMove:
		o.movePointer(x, y)
	case ui.PointerRelease, ui.PointerCancel:
		o.endPointer(ev.Kind == ui.PointerCancel)
	}
}

func (o *overlay) startPointer(x, y float64) {
	pt := ui.Point{X: float32(x), Y: float32(y)}
	if !o.hasSel.Peek() {
		if o.pressSelectionMode(x, y) {
			return
		}
		o.beginSelect(x, y)
		return
	}
	if idx := hitHandle(o.sel, pt.X, pt.Y); idx >= 0 {
		o.mode = dragResize
		o.resizeIdx = idx
		o.resizeStart = o.sel
		o.startX, o.startY = x, y
		return
	}
	if !pointInRect(o.sel, pt.X, pt.Y) {
		o.beginSelect(x, y)
		return
	}
	if o.curTool() != toolEraser && o.curTool() != toolAutoMosaic && o.curTool() != toolMove {
		if idx := hitAnnotationIndex(o.annots, pt); idx >= 0 {
			o.selAnnot = idx
			o.annotStart = o.annots[idx]
			o.annotMoved = false
			o.startX, o.startY = x, y
			if o.annots[idx].kind == toolArrow {
				ctrl, _ := arrowControl(o.annots[idx])
				if math.Hypot(float64(pt.X-ctrl.X), float64(pt.Y-ctrl.Y)) < 12 {
					o.pushUndo()
					o.mode = dragAnnotCurve
					return
				}
			}
			if o.annots[idx].kind == toolNumber && o.lastMods&ui.Shift != 0 {
				o.pushUndo()
				o.annots[idx].points = []ui.Point{o.annots[idx].a, pt}
				o.mode = dragAnnotLeader
				return
			}
			o.mode = dragAnnotMove
			return
		}
	}
	if o.curTool() == toolMove {
		o.mode = dragMoveSel
		o.moveStart = o.sel
		o.moveAnnots = cloneAnnotations(o.annots)
		o.moveUndo = cloneHistory(o.undo)
		o.moveRedo = cloneHistory(o.redo)
		o.moveEditAt = o.editAt
		o.startX, o.startY = x, y
		return
	}
	o.beginAnnot(pt)
}

func (o *overlay) movePointer(x, y float64) {
	o.setCursor(float32(x), float32(y))
	if o.mode == dragNone && !o.hasSel.Peek() {
		o.updateHoverTarget(float32(x), float32(y))
	}
	if o.shotMode == modeFree || o.shotMode == modeWindow {
		if o.moveSelectionMode(x, y) {
			return
		}
	}
	switch o.mode {
	case dragSelect:
		o.sel = clampRect(normalize(o.startX, o.startY, x, y),
			float64(o.dipW), float64(o.dipH))
		o.syncSelection()
	case dragMoveSel:
		dx := x - o.startX
		dy := y - o.startY
		dx = math.Max(-o.moveStart.X, math.Min(dx, float64(o.dipW)-o.moveStart.X-o.moveStart.W))
		dy = math.Max(-o.moveStart.Y, math.Min(dy, float64(o.dipH)-o.moveStart.Y-o.moveStart.H))
		o.sel = rectF{X: o.moveStart.X + dx, Y: o.moveStart.Y + dy, W: o.moveStart.W, H: o.moveStart.H}
		o.annots = translateAnnotations(o.moveAnnots, float32(dx), float32(dy))
		o.undo = translateHistory(o.moveUndo, float32(dx), float32(dy))
		o.redo = translateHistory(o.moveRedo, float32(dx), float32(dy))
		if o.moveEditAt != (ui.Point{}) {
			o.editAt = ui.Point{X: o.moveEditAt.X + float32(dx), Y: o.moveEditAt.Y + float32(dy)}
		}
		o.syncSelection()
	case dragResize:
		o.resizeTo(x, y)
		o.syncSelection()
	case dragAnnotMove:
		if !o.annotMoved {
			o.pushUndo()
			o.annotMoved = true
		}
		dx := float32(x - o.startX)
		dy := float32(y - o.startY)
		b := annotationBounds(o.annotStart)
		dx = float32(math.Max(-b.X, math.Min(float64(dx), float64(o.sel.X+o.sel.W-b.X-b.W))))
		dy = float32(math.Max(-b.Y, math.Min(float64(dy), float64(o.sel.Y+o.sel.H-b.Y-b.H))))
		if o.selAnnot >= 0 && o.selAnnot < len(o.annots) {
			next := translateAnnotations([]annotation{o.annotStart}, dx, dy)[0]
			o.annots[o.selAnnot] = next
		}
		o.canvas.Repaint()
	case dragAnnotCurve:
		if o.selAnnot >= 0 && o.selAnnot < len(o.annots) {
			a := &o.annots[o.selAnnot]
			ax, ay := float64(a.a.X), float64(a.a.Y)
			bx, by := float64(a.b.X), float64(a.b.Y)
			dx, dy := bx-ax, by-ay
			length := math.Hypot(dx, dy)
			if length > 1 {
				nx, ny := -dy/length, dx/length
				mx, my := (ax+bx)/2, (ay+by)/2
				proj := (x-mx)*nx + (y-my)*ny
				a.curve = clampFloat(proj/(length*0.4), -1.6, 1.6)
			}
			o.canvas.Repaint()
		}
	case dragAnnotLeader:
		if o.selAnnot >= 0 && o.selAnnot < len(o.annots) {
			a := &o.annots[o.selAnnot]
			a.points = []ui.Point{a.a, ui.Point{X: float32(x), Y: float32(y)}}
			o.canvas.Repaint()
		}
	case dragAnnot:
		o.moveAnnotation(float32(x), float32(y))
	}
}

// hoverPointer handles moves with no button held. mygo's OnPointer only
// receives PointerMove while a press is down (presses follow the pointer
// through pointerTo; plain hover goes through track/OnPointerMove), so the
// hover half of the pointer flow is wired separately.
func (o *overlay) hoverPointer(x, y float64) {
	if o.closed || o.mode != dragNone {
		return
	}
	o.setCursor(float32(x), float32(y))
	// Long-shot mode follows the pointer with its 2x magnifier, which
	// otherwise only moved while a button was held.
	if o.long != nil {
		o.longPointer(x, y, ui.PointerMove, 0)
		o.canvas.Repaint()
		return
	}
	if o.histPreview || o.ocrOn.Peek() || o.hasSel.Peek() {
		return
	}
	o.updateHoverTarget(float32(x), float32(y))
	o.scheduleUia()
	// A window-mode session opened before enumeration finished has no
	// targets yet; ask the mode flow to populate them on the first move.
	if o.shotMode == modeWindow && len(o.targets) == 0 {
		o.moveSelectionMode(x, y)
	}
}

func (o *overlay) endPointer(cancelled bool) {
	mode := o.mode
	o.mode = dragNone
	if cancelled {
		o.draft = nil
		if mode == dragSelect {
			o.sel = rectF{}
			o.syncSelection()
		} else {
			o.canvas.Repaint()
		}
		return
	}
	switch mode {
	case dragSelect:
		if o.sel.W < 3 || o.sel.H < 3 {
			o.sel = rectF{}
			// A plain click (no drag) on a detected window captures that
			// window, matching PixPin's default hover-then-click flow.
			if o.shotMode == modeRect {
				idx := o.pressTarget
				if idx < 0 || idx >= len(o.targets) ||
					!pointInRect(o.targets[idx].Rect, o.cursorX, o.cursorY) {
					idx = pickHoverTarget(o.targets, o.cursorX, o.cursorY)
				}
				if idx >= 0 && idx < len(o.targets) {
					o.sel = o.targets[idx].Rect
					src := o.targets[idx]
					o.selSource = &src
				}
			}
		}
		if o.shotMode == modeFree {
			o.finishFree()
			return
		}
		o.syncSelection()
		if !o.sel.empty() {
			o.afterSelect()
		}
	case dragAnnot:
		o.commitDraft()
	case dragAnnotMove:
		o.annotMoved = false
		o.canvas.Repaint()
	case dragAnnotCurve, dragAnnotLeader:
		o.canvas.Repaint()
	}
	o.canvas.Repaint()
}

func (o *overlay) beginSelect(x, y float64) {
	o.mode = dragSelect
	o.pressTarget = o.targetIdx
	o.targetIdx = -1
	o.startX, o.startY = x, y
	o.sel = rectF{}
	o.selSource = nil
	o.annots = nil
	o.draft = nil
	o.undo = nil
	o.redo = nil
	o.nextNumber = 1
	o.editAt = ui.Point{}
	o.syncSelection()
}

func (o *overlay) beginAnnot(pt ui.Point) {
	pt = o.clampToSel(pt)
	switch o.curTool() {
	case toolText:
		o.beginText(pt)
	case toolWatermark:
		o.beginTextAs(pt, toolWatermark)
	case toolAutoMosaic:
		if len(o.ocrWords) > 0 && o.ocrSel == o.sel {
			if !o.addMosaicAt(pt) {
				o.toast("点击识别到的文字补加打码")
			}
			return
		}
		o.runOCR(purposeMosaic)
	case toolNumber:
		o.pushUndo()
		o.annots = append(o.annots, annotation{kind: toolNumber, a: pt,
			number: o.nextNumber, ink: o.markInk, stroke: o.stroke})
		o.nextNumber++
		o.canvas.Repaint()
	default:
		o.mode = dragAnnot
		o.draft = &annotation{kind: o.curTool(), a: pt, b: pt, ink: o.markInk, stroke: o.stroke}
		if o.draft.kind == toolArrow {
			o.draft.style = o.arrowStyle
		}
		if o.draft.kind == toolWatermark {
			o.draft.style = o.waterStyle
			o.draft.size = o.waterSize
			o.draft.opacity = o.waterAlpha
			o.draft.ink = o.waterColor
		}
		if o.draft.kind == toolSpotlight {
			o.draft.style = o.spotStyle
			o.draft.opacity = o.spotAlpha
		}
		if o.draft.kind == toolMagnifier {
			o.draft.style = o.zoomStyle
			o.draft.size = o.zoomFactor
		}
		if o.curTool() == toolPen || o.curTool() == toolHighlighter || o.curTool() == toolPolyline {
			o.draft.points = []ui.Point{pt}
		}
		o.canvas.Repaint()
	}
}

func (o *overlay) moveAnnotation(x, y float32) {
	if o.draft == nil {
		return
	}
	pt := o.clampToSel(ui.Point{X: x, Y: y})
	if o.draft.kind == toolPen || o.draft.kind == toolHighlighter || o.draft.kind == toolPolyline {
		if o.lastMods&ui.Shift != 0 && o.draft.kind == toolPen {
			o.draft.points = []ui.Point{o.draft.points[0], pt}
			o.canvas.Repaint()
			return
		}
		if len(o.draft.points) > 0 {
			last := o.draft.points[len(o.draft.points)-1]
			if math.Hypot(float64(pt.X-last.X), float64(pt.Y-last.Y)) < 1.5 {
				return
			}
		}
		o.draft.points = append(o.draft.points, pt)
	} else {
		if o.lastMods&ui.Shift != 0 && (o.draft.kind == toolArrow || o.draft.kind == toolPolyline) {
			pt = snapAngle(o.draft.a, pt)
		}
		o.draft.b = pt
	}
	o.canvas.Repaint()
}

func (o *overlay) commitDraft() {
	if o.draft == nil {
		return
	}
	d := *o.draft
	o.draft = nil
	valid := true
	switch d.kind {
	case toolRect, toolEllipse, toolMosaic, toolSpotlight, toolMagnifier:
		r := annotationRect(d)
		valid = r.W >= 4 && r.H >= 4
	case toolArrow:
		valid = math.Hypot(float64(d.b.X-d.a.X), float64(d.b.Y-d.a.Y)) >= 6
	case toolPen, toolHighlighter, toolPolyline:
		valid = len(d.points) >= 2
	case toolEraser:
		valid = true
	}
	if !valid {
		o.canvas.Repaint()
		return
	}
	o.pushUndo()
	if d.kind == toolEraser {
		r := annotationRect(d)
		kept := o.annots[:0]
		for _, a := range o.annots {
			if !annotationTouches(a, r) {
				kept = append(kept, a)
			}
		}
		o.annots = kept
	} else {
		o.annots = append(o.annots, d)
	}
	o.canvas.Repaint()
}

func (o *overlay) resizeTo(x, y float64) {
	dx := x - o.startX
	dy := y - o.startY
	r := o.resizeStart
	x0, y0, x1, y1 := r.X, r.Y, r.X+r.W, r.Y+r.H
	switch o.resizeIdx {
	case 0:
		x0 += dx
		y0 += dy
	case 1:
		y0 += dy
	case 2:
		x1 += dx
		y0 += dy
	case 3:
		x0 += dx
	case 4:
		x1 += dx
	case 5:
		x0 += dx
		y1 += dy
	case 6:
		y1 += dy
	case 7:
		x1 += dx
		y1 += dy
	}
	x0 = math.Max(0, math.Min(x0, x1-8))
	y0 = math.Max(0, math.Min(y0, y1-8))
	x1 = math.Min(float64(o.dipW), math.Max(x1, x0+8))
	y1 = math.Min(float64(o.dipH), math.Max(y1, y0+8))
	o.sel = rectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

func (o *overlay) clampToSel(p ui.Point) ui.Point {
	return ui.Point{
		X: float32(math.Max(o.sel.X, math.Min(float64(p.X), o.sel.X+o.sel.W))),
		Y: float32(math.Max(o.sel.Y, math.Min(float64(p.Y), o.sel.Y+o.sel.H))),
	}
}

func (o *overlay) syncSelection() {
	valid := !o.sel.empty()
	o.hasSel.Set(valid)
	if valid {
		x, y := toolbarPos(o.sel, float64(o.dipW), float64(o.dipH), toolbarW, toolbarH)
		o.toolX.Set(x)
		o.toolY.Set(y)
	}
	o.updateInfo()
	o.canvas.Repaint()
}

func (o *overlay) key(k ui.KeyEvent) bool {
	if o.editOn.Peek() {
		return false
	}
	switch k.Key {
	case ui.KeyEscape:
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
	}
	if k.Mods&ui.Ctrl != 0 {
		switch k.Key {
		case ui.KeyC:
			o.copy()
			return true
		case ui.KeyP:
			o.pin()
			return true
		case ui.KeyR:
			o.record()
			return true
		case ui.KeyZ:
			if k.Mods&ui.Shift != 0 {
				o.redoLast()
			} else {
				o.undoLast()
			}
			return true
		case ui.KeyY:
			o.redoLast()
			return true
		}
		return false
	}
	if k.Mods != 0 || !o.hasSel.Peek() {
		return false
	}
	switch k.Key {
	case ui.KeyV:
		o.setTool(toolMove)
	case ui.KeyR:
		o.setTool(toolRect)
	case ui.KeyO:
		o.setTool(toolEllipse)
	case ui.KeyA:
		o.setTool(toolArrow)
	case ui.KeyP:
		o.setTool(toolPen)
	case ui.KeyH:
		o.setTool(toolHighlighter)
	case ui.KeyT:
		o.setTool(toolText)
	case ui.KeyN:
		o.setTool(toolNumber)
	case ui.KeyM:
		o.setTool(toolMosaic)
	default:
		return false
	}
	return true
}

func (o *overlay) curTool() toolKind {
	return o.toolSig.Peek()
}

func (o *overlay) setTool(k toolKind) {
	o.commitText()
	o.draft = nil
	if k == toolAutoMosaic {
		o.ocrWords = nil
		o.ocrSel = rectF{}
	}
	o.toolSig.Set(k)
	o.canvas.Repaint()
}

func (o *overlay) draw(p *ui.Painter, r ui.Rect) {
	if o.bmp == nil {
		return
	}
	if o.long != nil {
		o.drawLong(p, r)
		return
	}
	if o.histPreview {
		o.drawHistory(p, r)
		return
	}
	o.setSize(r.W, r.H)
	p.ImageRegion(o.bmp, ui.Rect{}, ui.Rect{W: r.W, H: r.H})
	p.Fill(ui.Rect{W: r.W, H: r.H}, sty.RGBA(0, 0, 0, 0.45), 0)
	if o.sel.empty() && o.targetIdx >= 0 && o.targetIdx < len(o.targets) {
		o.drawTargetCut(p, r)
	}

	if !o.sel.empty() {
		bw, bh := o.bmp.Size()
		sx, sy := float64(bw)/float64(r.W), float64(bh)/float64(r.H)
		src := ui.Rect{
			X: float32(o.sel.X * sx),
			Y: float32(o.sel.Y * sy),
			W: float32(o.sel.W * sx),
			H: float32(o.sel.H * sy),
		}
		dst := ui.Rect{
			X: float32(o.sel.X),
			Y: float32(o.sel.Y),
			W: float32(o.sel.W),
			H: float32(o.sel.H),
		}
		p.ImageRegion(o.bmp, src, dst)
		p.Border(dst, overlayAccent, 1, 0)
		o.drawAnnotations(p, o.sel)
		o.drawAnnotationHandles(p)
		o.handles(p, dst)
		o.sizeLabel(p, dst, int(o.sel.W*sx), int(o.sel.H*sy))
	} else {
		o.hint(p, r)
	}
	o.drawSnapTarget(p)
	o.drawPaths(p)
	o.drawGuides(p)
	o.drawModeBadge(p, r)
	o.drawMagnifier(p, r)
}

func (o *overlay) drawAnnotations(p *ui.Painter, clip rectF) {
	p.ClipPath(rectPath(clip), func() {
		for i := range o.annots {
			o.drawAnnotation(p, &o.annots[i])
		}
		if o.draft != nil {
			o.drawAnnotation(p, o.draft)
		}
	})
}

func (o *overlay) handles(p *ui.Painter, r ui.Rect) {
	pts := []ui.Point{
		{X: r.X, Y: r.Y}, {X: r.X + r.W/2, Y: r.Y}, {X: r.X + r.W, Y: r.Y},
		{X: r.X, Y: r.Y + r.H/2}, {X: r.X + r.W, Y: r.Y + r.H/2},
		{X: r.X, Y: r.Y + r.H}, {X: r.X + r.W/2, Y: r.Y + r.H}, {X: r.X + r.W, Y: r.Y + r.H},
	}
	for _, pt := range pts {
		box := ui.Rect{X: pt.X - 3, Y: pt.Y - 3, W: 6, H: 6}
		p.Fill(box, overlayWhite, 1)
		p.Border(box, overlayAccent, 1, 1)
	}
}

func (o *overlay) sizeLabel(p *ui.Painter, r ui.Rect, w, h int) {
	label := fmt.Sprintf("%d × %d", w, h)
	layout := p.ShapeText(label, sty.Of(sty.FontSize(11), sty.TextColor(overlayWhite)), 400)
	x := r.X + 6
	y := r.Y + r.H - layout.Height - 8
	if y < r.Y+4 {
		y = r.Y + 4
	}
	p.Fill(ui.Rect{X: x - 5, Y: y - 3, W: layout.Width + 10, H: layout.Height + 6},
		sty.RGBA(0, 0, 0, 0.66), 3)
	p.Text(layout, x, y, overlayWhite)
}

func (o *overlay) hint(p *ui.Painter, r ui.Rect) {
	label := "悬停识别窗口 · 拖动选择区域 · Enter 复制 · Esc 取消"
	if o.recordMode {
		label = "悬停识别窗口 · 拖动选择区域 · Enter 开始录制 · Esc 取消"
	}
	layout := p.ShapeText(label, sty.Of(sty.FontSize(13), sty.TextColor(overlayWhite)), 600)
	x := (r.W - layout.Width) / 2
	y := float32(28)
	p.Fill(ui.Rect{X: x - 12, Y: y - 6, W: layout.Width + 24, H: layout.Height + 12},
		sty.RGBA(0, 0, 0, 0.6), 6)
	p.Text(layout, x, y, overlayWhite)
}

func (o *overlay) toolbar() {
	bar := ui.Row().
		Style(sty.Position(sty.Absolute), sty.Left(o.toolX), sty.Top(o.toolY),
			sty.Height(toolbarH), sty.PaddingX(6), sty.Gap(3),
			sty.Radius(12), sty.Background(toolbarBg),
			sty.BorderWidth(1), sty.BorderColor(toolbarBorder),
			sty.Shadow(sty.BoxShadow{Y: 8, Blur: 20, Color: sty.RGBA(0, 0, 0, 0.22)}),
			sty.Align(sty.Center))
	bar.Children(func() {
		o.toolGroup(toolMove)
		o.toolDivider()
		shown := 0
		for _, kind := range o.toolOrder {
			if sig := o.toolHidden[kind]; sig != nil {
				k := kind
				ui.Show(sig, func() {}, func() {
					if shown > 0 && shown%3 == 0 {
						o.toolDivider()
					}
					o.toolIcon(k)
					shown++
				})
				continue
			}
			if shown > 0 && shown%3 == 0 {
				o.toolDivider()
			}
			o.toolIcon(kind)
			shown++
		}
		o.toolDivider()
		o.actionGroup()
	})
}

func (o *overlay) toolGroup(kinds ...toolKind) {
	group := ui.Row().Style(sty.Gap(1), sty.Align(sty.Center))
	group.Children(func() {
		for _, k := range kinds {
			o.toolIcon(k)
		}
	})
}

func (o *overlay) toolIcon(kind toolKind) {
	def := toolDefOf(kind)
	active := func() sty.Color {
		if o.toolSig.Get() == kind {
			return toolbarActiveBg
		}
		return sty.RGBA(0, 0, 0, 0)
	}
	ink := func() sty.Color {
		if o.toolSig.Get() == kind {
			return toolbarActiveFg
		}
		return toolbarInk
	}
	btn := ui.Box().
		Style(sty.Width(30), sty.Height(30), sty.Radius(6),
			sty.Align(sty.Center), sty.Justify(sty.Center),
			sty.Background(active), sty.Cursor(sty.CursorPointer),
			sty.Hover(sty.Background(toolbarHoverBg)), uimotion.Colors()).
		Tooltip(def.label + " (" + def.key + ")")
	btn.OnClick(func() { o.setTool(kind) })
	btn.OnPointer(func(ev ui.PointerEvent) { o.toolPointer(ev, kind) })
	btn.Children(func() {
		ui.Icon(def.icon).Style(sty.FontSize(16), sty.TextColor(ink))
	})
}

// toolPointer reorders or hides a tool: Alt+click hides it, Alt+drag moves it
// in the persisted order (the new order applies to the next overlay).
func (o *overlay) toolPointer(ev ui.PointerEvent, kind toolKind) {
	if ev.Mods&ui.Alt != 0 && ev.Kind == ui.PointerPress {
		if sig := o.toolHidden[kind]; sig != nil {
			sig.Set(!sig.Peek())
			o.persistToolSettings()
			if sig.Peek() {
				o.toast("已隐藏工具：" + toolDefOf(kind).label + "（Alt+点击恢复）")
			} else {
				o.toast("已恢复工具：" + toolDefOf(kind).label)
			}
		}
		return
	}
	switch ev.Kind {
	case ui.PointerPress:
		o.dragTool = kind
		o.dragToolIdx = -1
		for i, k := range o.toolOrder {
			if k == kind {
				o.dragToolIdx = i
			}
		}
	case ui.PointerMove:
		if o.dragTool != kind || o.dragToolIdx < 0 {
			return
		}
		x := ev.Window.X - o.toolX.Peek() - 46
		if x < 0 {
			return
		}
		target := int(x / 33)
		target = max(0, min(target, len(o.toolOrder)-1))
		if target == o.dragToolIdx {
			return
		}
		next := append([]toolKind(nil), o.toolOrder...)
		next = append(next[:o.dragToolIdx], next[o.dragToolIdx+1:]...)
		next = append(next[:target], append([]toolKind{kind}, next[target:]...)...)
		o.toolOrder = next
		o.dragToolIdx = target
		o.persistToolSettings()
		o.toast("工具栏顺序已保存，下次截图生效")
	case ui.PointerRelease, ui.PointerCancel:
		o.dragTool = 0
		o.dragToolIdx = -1
	}
}

func (o *overlay) persistToolSettings() {
	if o.mgr == nil || o.mgr.send == nil {
		return
	}
	order := toolOrderString(o.toolOrder)
	var hidden []string
	for _, k := range o.toolOrder {
		if sig := o.toolHidden[k]; sig != nil && sig.Peek() {
			hidden = append(hidden, toolSlug(k))
		}
	}
	_ = o.mgr.send(proto.Msg{T: "set", Key: "app.shot_tool_order", Value: order})
	_ = o.mgr.send(proto.Msg{T: "set", Key: "app.shot_hidden_tools",
		Value: strings.Join(hidden, ",")})
}

func (o *overlay) actionGroup() {
	group := ui.Row().Style(sty.Gap(1), sty.Align(sty.Center))
	group.Children(func() {
		o.actionIcon(iconCopy, "复制", "Enter", true, o.copy)
		o.actionIcon(iconPinTool, "贴图", "Ctrl+P", false, o.pin)
		o.actionIcon(iconRecord, "录制", "Ctrl+R", false, o.record)
		o.actionIcon(iconClose, "取消", "Esc", false, o.finish)
	})
}

func (o *overlay) actionIcon(icon *ui.SVG, label, shortcut string, accent bool, fn func()) {
	col := toolbarInk
	if accent {
		col = toolbarActiveFg
	}
	btn := ui.Box().
		Style(sty.Width(30), sty.Height(30), sty.Radius(6),
			sty.Align(sty.Center), sty.Justify(sty.Center),
			sty.Cursor(sty.CursorPointer),
			sty.Hover(sty.Background(toolbarHoverBg)), uimotion.Colors()).
		Tooltip(label + " (" + shortcut + ")")
	btn.OnClick(func() {
		o.commitText()
		fn()
	})
	btn.Children(func() {
		ui.Icon(icon).Style(sty.FontSize(16), sty.TextColor(col))
	})
}

func (o *overlay) toolDivider() {
	ui.Box().Style(sty.Width(1), sty.Height(18), sty.MarginX(3),
		sty.Background(sty.RGBA(0, 0, 0, 0.10)))
}

func (o *overlay) pushUndo() {
	o.undo = append(o.undo, cloneAnnotations(o.annots))
	o.redo = nil
}

func (o *overlay) undoLast() {
	if len(o.undo) == 0 {
		return
	}
	o.redo = append(o.redo, cloneAnnotations(o.annots))
	o.annots = cloneAnnotations(o.undo[len(o.undo)-1])
	o.undo = o.undo[:len(o.undo)-1]
	o.draft = nil
	o.recountNumbers()
	o.canvas.Repaint()
}

func (o *overlay) redoLast() {
	if len(o.redo) == 0 {
		return
	}
	o.undo = append(o.undo, cloneAnnotations(o.annots))
	o.annots = cloneAnnotations(o.redo[len(o.redo)-1])
	o.redo = o.redo[:len(o.redo)-1]
	o.draft = nil
	o.recountNumbers()
	o.canvas.Repaint()
}

func (o *overlay) recountNumbers() {
	next := 1
	for _, a := range o.annots {
		if a.kind == toolNumber && a.number >= next {
			next = a.number + 1
		}
	}
	o.nextNumber = next
}

func (o *overlay) beginText(pt ui.Point) {
	o.beginTextAs(pt, toolText)
}

func (o *overlay) beginTextAs(pt ui.Point, kind toolKind) {
	o.editKind = kind
	o.editAnnot = -1
	o.editAt = pt
	if x := float64(o.editAt.X); x+244 > float64(o.dipW) {
		o.editAt.X = float32(math.Max(4, float64(o.dipW)-244))
	}
	if y := float64(o.editAt.Y); y+34 > float64(o.dipH) {
		o.editAt.Y = float32(math.Max(4, float64(o.dipH)-34))
	}
	o.editVal.Set("")
	o.editOn.Set(true)
}

func (o *overlay) beginEditAnnot(idx int) {
	if idx < 0 || idx >= len(o.annots) {
		return
	}
	a := o.annots[idx]
	o.editKind = a.kind
	o.editAnnot = idx
	o.editAt = ui.Point{X: a.a.X, Y: a.a.Y - 28}
	if y := float64(o.editAt.Y); y < 4 {
		o.editAt.Y = 4
	}
	o.editVal.Set(a.text)
	if a.kind == toolNumber {
		o.editVal.Set(strconv.Itoa(a.number))
	}
	if a.kind == toolText && a.family != "" {
		o.textFamily = a.family
	}
	o.editOn.Set(true)
}

func (o *overlay) textEditor() {
	in := ui.TextInput(o.editVal)
	in.Style(sty.Position(sty.Absolute), sty.Left(o.editAt.X), sty.Top(o.editAt.Y),
		sty.Width(240), sty.Height(30), sty.PaddingX(6),
		sty.Radius(4), sty.Background(toolbarBg),
		sty.BorderWidth(1), sty.BorderColor(overlayAccent),
		sty.FontSize(14), sty.TextColor(sty.RGB(28, 30, 34)))
	in.Placeholder("输入文字，Enter 确认")
	in.OnSubmit(func() { o.commitText() })
	in.OnTextKey(func(k ui.TextKey) bool {
		if k.Key == ui.KeyEscape {
			o.cancelText()
			return true
		}
		return false
	})
	in.OnFocus(func(focused bool) {
		if !focused && o.editOn.Peek() {
			o.commitText()
		}
	})
	o.editInput = in
	time.AfterFunc(10*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			if !o.closed && o.editInput == in && o.editOn.Peek() {
				in.Focus()
			}
		})
	})
}

func (o *overlay) commitText() {
	if !o.editOn.Peek() {
		return
	}
	text := strings.TrimSpace(o.editVal.Get())
	at := o.editAt
	idx := o.editAnnot
	kind := o.editKind
	o.editOn.Set(false)
	o.editInput = nil
	o.editAnnot = -1
	if idx >= 0 && idx < len(o.annots) {
		o.pushUndo()
		switch o.annots[idx].kind {
		case toolNumber:
			if n, err := strconv.Atoi(text); err == nil && n >= 0 {
				o.annots[idx].number = n
			} else {
				o.annots[idx].label = text
			}
		case toolArrow:
			o.annots[idx].label = text
		default:
			o.annots[idx].text = text
		}
		o.focusCanvas()
		o.canvas.Repaint()
		return
	}
	if text != "" {
		o.pushUndo()
		if kind == 0 {
			kind = toolText
		}
		mark := annotation{kind: kind, a: at, text: text}
		if kind == toolText {
			mark.size = o.textSize
			mark.bold = o.textBold
			mark.italic = o.textItalic
			mark.outline = o.textOutline
			mark.family = o.textFamily
			mark.wrap = textWrapDIP(o.sel.W)
			mark.bg = o.textBG
			mark.ink = o.markInk
		}
		if kind == toolWatermark {
			mark.style = o.waterStyle
			mark.size = o.waterSize
			mark.opacity = o.waterAlpha
			mark.ink = o.waterColor
		}
		o.annots = append(o.annots, mark)
	} else if kind == toolWatermark {
		o.pushUndo()
		o.annots = append(o.annots, annotation{kind: toolWatermark, a: at,
			text: time.Now().Format("2006-01-02 15:04"), style: o.waterStyle,
			size: o.waterSize, opacity: o.waterAlpha, ink: o.waterColor})
	}
	o.focusCanvas()
	o.canvas.Repaint()
}

func (o *overlay) cancelText() {
	if !o.editOn.Peek() {
		return
	}
	o.editOn.Set(false)
	o.editInput = nil
	o.focusCanvas()
	o.canvas.Repaint()
}

func (o *overlay) focusCanvas() {
	time.AfterFunc(10*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			if !o.closed {
				o.canvas.Focus()
			}
		})
	})
}

func (o *overlay) cropRect() (image.Rectangle, *image.RGBA) {
	if o.sel.empty() {
		return image.Rectangle{}, nil
	}
	bw, bh := o.bmp.Size()
	sx := float64(bw) / float64(o.dipW)
	sy := float64(bh) / float64(o.dipH)
	r := image.Rect(
		int(float64(o.sel.X)*sx+0.5),
		int(float64(o.sel.Y)*sy+0.5),
		int((float64(o.sel.X)+float64(o.sel.W))*sx+0.5),
		int((float64(o.sel.Y)+float64(o.sel.H))*sy+0.5),
	).Intersect(image.Rect(0, 0, bw, bh))
	if r.Empty() {
		return image.Rectangle{}, nil
	}
	return r, cropRGBA(o.src, r)
}

func scalePoints(a *annotation, sx, sy float32) {
	a.a.X *= sx
	a.a.Y *= sy
	a.b.X *= sx
	a.b.Y *= sy
	for i := range a.points {
		a.points[i].X *= sx
		a.points[i].Y *= sy
	}
	if a.size > 0 {
		a.size *= float64((sx + sy) / 2)
	}
	if a.stroke > 0 {
		a.stroke *= float64((sx + sy) / 2)
	}
	if a.wrap > 0 {
		a.wrap *= float64((sx + sy) / 2)
	}
}

func (o *overlay) copy() {
	if o.sel.empty() {
		return
	}
	_, img := o.renderSelection()
	if img == nil {
		return
	}
	if err := writeImageToClipboard(img); err != nil {
		log.Printf("shot: clipboard: %v", err)
		_ = o.mgr.send(proto.Msg{T: "toast", Text: "复制失败"})
		return
	}
	o.addShotHistory(img)
	o.finish()
	if o.mgr != nil && o.mgr.opts.AutoPaste {
		time.AfterFunc(120*time.Millisecond, sendCtrlV)
	}
}

func (o *overlay) pin() {
	if o.sel.empty() {
		return
	}
	r, img := o.renderSelection()
	if img == nil {
		return
	}
	phys := image.Rect(
		o.phys.Min.X+r.Min.X,
		o.phys.Min.Y+r.Min.Y,
		o.phys.Min.X+r.Max.X,
		o.phys.Min.Y+r.Max.Y,
	)
	if o.exportPad > 0 {
		pad := int(math.Round(o.exportPad * math.Max(o.scaleX(), o.scaleY())))
		phys = image.Rect(phys.Min.X-pad, phys.Min.Y-pad, phys.Max.X+pad, phys.Max.Y+pad)
	}
	o.mgr.addPin(img, phys)
	o.addShotHistory(img)
	o.finish()
}

// pinLiveWindow pins the window under the selection (or the snapped window)
// and keeps it live, so the pin follows the window while it moves.
func (o *overlay) pinLiveWindow() {
	var t *snapTarget
	if o.selSource != nil && o.selSource.HWND != 0 && !o.selSource.Element {
		t = o.selSource
	} else {
		if len(o.targets) == 0 {
			o.refreshTargets()
		}
		if i := pickSnapTarget(o.targets, o.cursorX, o.cursorY); i >= 0 {
			t = &o.targets[i]
		}
	}
	if t == nil || t.HWND == 0 {
		o.toast("光标下没有可贴图的窗口")
		return
	}
	o.finish()
	o.mgr.PinWindow(t.HWND, t.AppName, t.Title)
}

// record hands the selected physical rectangle to the recorder, then closes
// the dimmed overlay so the capture sees the real screen.
func (o *overlay) record() {
	if o.sel.empty() || o.mgr.rec == nil || o.bmp == nil {
		return
	}
	r, _ := o.cropRect()
	if r.Empty() {
		return
	}
	bw, _ := o.bmp.Size()
	scale := float64(bw) / float64(o.dipW)
	abs := r.Add(o.phys.Min)
	monX := int(math.Round(float64(o.phys.Min.X) / scale))
	monY := int(math.Round(float64(o.phys.Min.Y) / scale))
	bx := monX + int(o.sel.X+o.sel.W) - rec.BarWidth
	by := monY + int(o.sel.Y+o.sel.H) + 8
	if by+rec.BarHeight > monY+int(o.dipH)-8 {
		by = monY + int(o.sel.Y) - rec.BarHeight - 8
	}
	if bx < monX+8 {
		bx = monX + 8
	}
	if by < monY+8 {
		by = monY + 8
	}
	opt := rec.StartOptions{Rect: abs, BarX: bx, BarY: by}
	if o.selSource != nil && o.selSource.HWND != 0 &&
		(o.shotMode == modeWindow || o.shotMode == modeMulti) {
		opt.HWND = o.selSource.HWND
		opt.App = o.selSource.AppName
		opt.Title = o.selSource.Title
	}
	o.finish()
	o.mgr.rec.StartWith(opt)
}

func (o *overlay) finish() {
	if o.closed {
		return
	}
	o.stopRefresh()
	log.Printf("shot: overlay finish")
	o.closed = true
	if o.uiaTimer != nil {
		o.uiaTimer.Stop()
		o.uiaTimer = nil
	}
	if o.win != nil {
		o.win.Destroy()
		o.win = nil
	}
	o.src = nil
	o.bmp = nil
	o.histImg = nil
	o.histBmp = nil
	o.long = nil
	o.longBmp = nil
	o.targets = nil
	o.contours = nil
	o.selSource = nil
	o.histList = nil
	o.selHist = nil
	o.mgr.done()
}
