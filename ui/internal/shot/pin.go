//go:build !noscreencapture

package shot

import (
	"fmt"
	"image"
	"image/color"
	"log"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo"
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/uibg"
	"github.com/winpaste/ui/internal/uimotion"
)

// pinPad is the transparent margin around a pin, in DIP. The pin paints its
// own soft shadow there: DWM's shadow would extend the frame into the content,
// and a shadowless frameless window reads as part of the app underneath,
// which is what made pins hard to tell apart.
const pinPad = 12

// pinWindow is one image pinned above other windows. Clicking it focuses the
// pin (so its PixPin-style shortcuts work) without touching the clipboard
// panel's zero-focus Win+V path.
type pinWindow struct {
	mgr     *Manager
	win     *mygo.Window
	capture *image.RGBA
	orig    *image.RGBA
	img     *image.RGBA
	bmp     *ui.Bitmap

	// phys is the physical rectangle at zoom 1. displayRect applies zoom.
	phys image.Rectangle
	zoom float64

	id           int64
	name         string
	group        int
	opacity      float64
	top          bool
	locked       bool
	clickThrough bool

	thumb    bool
	fullPhys image.Rectangle
	thumbSrc rectF
	hidden   bool

	// A live window pin re-captures hwnd and follows its DWM frame.
	liveHwnd  uintptr
	liveStop  chan struct{}
	liveGen   int
	livePause bool

	// Annotations baked onto the pin: orig is what H falls back to.
	baseAnnot   *image.RGBA
	annots      []annotation
	marksHidden bool

	// In-place annotation session. Coordinates are DIPs relative to the
	// image's top-left corner, so marks scale back into pixels on commit.
	annotating     bool
	annotAnnots    []annotation
	annotDraft     *annotation
	annotUndo      [][]annotation
	annotRedo      [][]annotation
	annotNext      int
	annotEditAt    ui.Point
	annotEditInput *ui.TextInputElement
	annotLivePause bool
	annotInk       color.RGBA

	hover        *ui.Signal[bool]
	menuOpen     *ui.Signal[bool]
	menuX        *ui.Signal[float32]
	menuY        *ui.Signal[float32]
	renameOn     *ui.Signal[bool]
	renameVal    *ui.Signal[string]
	annotOn      *ui.Signal[bool]
	annotTool    *ui.Signal[toolKind]
	annotEditOn  *ui.Signal[bool]
	annotEditVal *ui.Signal[string]

	dragThumb bool
	dragPan   bool
	dragStart ui.Point
	startSrc  rectF
	// dragMove tracks a manual window move. The root also takes pointer
	// events for the context menu and shake-to-keep, and mygo only lets a
	// pure DragWindow node move the window, so the pin moves itself.
	dragMove     bool
	dragWinStart image.Rectangle
	dragCursor   image.Point
	shakeDir     int
	shakeN       int
	shakeAt      time.Time

	// bgClear runs once: the window root must not paint the theme background
	// over the pin's shadow margin.
	bgClear bool
}

func newPin(mgr *Manager, img *image.RGBA, phys image.Rectangle) *pinWindow {
	p := &pinWindow{
		mgr:          mgr,
		capture:      img,
		orig:         img,
		img:          img,
		bmp:          ui.NewBitmap(img),
		phys:         phys,
		zoom:         1,
		opacity:      1,
		top:          true,
		group:        mgr.activeGroup,
		thumbSrc:     rectF{X: 0.2, Y: 0.2, W: 0.6, H: 0.6},
		liveStop:     make(chan struct{}),
		hover:        ui.NewSignal(false),
		menuOpen:     ui.NewSignal(false),
		menuX:        ui.NewSignal(float32(0)),
		menuY:        ui.NewSignal(float32(0)),
		renameOn:     ui.NewSignal(false),
		renameVal:    ui.NewSignal(""),
		annotOn:      ui.NewSignal(false),
		annotTool:    ui.NewSignal(toolRect),
		annotEditOn:  ui.NewSignal(false),
		annotEditVal: ui.NewSignal(""),
	}
	if img != nil {
		b := img.Bounds()
		if phys.Empty() {
			p.phys = image.Rect(100, 100, 100+b.Dx(), 100+b.Dy())
		}
	}
	p.createWindow()
	mgr.nextPinID++
	p.id = mgr.nextPinID
	return p
}

func (p *pinWindow) createWindow() {
	r := p.displayRect()
	p.win = mygo.NewWindow(mygo.WindowOptions{
		Title:           "WinPaste 贴图",
		Width:           max(r.Dx(), 1),
		Height:          max(r.Dy(), 1),
		Hidden:          true,
		Frameless:       true,
		Transparent:     true,
		AlwaysOnTop:     true,
		SkipTaskbar:     true,
		DisableFocus:    false,
		DisableResize:   true,
		DisableMinimize: true,
		DisableMaximize: true,
		// The pin draws its own shadow in the margin around the image.
		// DWM's shadow would extend the frame into the content and hide
		// the image's first row.
		DisableShadow: true,
		CornerRadius:  0,
		Content:       ui.View(p.view),
	})
	p.win.OnClose(func(e *mygo.CloseEvent) {
		e.PreventDefault()
		if p.locked {
			p.toast("贴图已锁定")
			return
		}
		p.close()
	})
	p.win.OnFocus(func() {
		if !p.annotating {
			p.hover.Set(true)
		}
	})
}

func (p *pinWindow) show() {
	if p.win == nil {
		return
	}
	p.hidden = false
	setWindowPhysical(p.win.NativeHandle(), p.displayRect())
	p.win.SetOpacity(p.opacity)
	p.win.ShowInactive()
	p.startLive()
	p.saveSoon()
}

func (p *pinWindow) displayRect() image.Rectangle {
	return p.contentRect().Inset(-p.padPhys())
}

// contentRect is the image itself on screen, without the shadow margin.
func (p *pinWindow) contentRect() image.Rectangle {
	r := p.phys
	if r.Empty() && p.img != nil {
		b := p.img.Bounds()
		r = image.Rect(r.Min.X, r.Min.Y, r.Min.X+b.Dx(), r.Min.Y+b.Dy())
	}
	if p.thumb {
		r = image.Rect(r.Min.X, r.Min.Y, r.Min.X+max(240, r.Dx()/2), r.Min.Y+max(160, r.Dy()/3))
	} else {
		w := max(1, int(math.Round(float64(r.Dx())*p.zoom)))
		h := max(1, int(math.Round(float64(r.Dy())*p.zoom)))
		r = image.Rect(r.Min.X, r.Min.Y, r.Min.X+w, r.Min.Y+h)
	}
	return r
}

func (p *pinWindow) syncWindow() {
	if p.win == nil {
		return
	}
	setWindowPhysical(p.win.NativeHandle(), p.displayRect())
	p.win.SetOpacity(p.opacity)
	p.win.SetAlwaysOnTop(p.top)
	p.win.SetIgnoreMouseEvents(p.clickThrough)
	p.win.Invalidate()
	p.saveSoon()
}

func (p *pinWindow) close() {
	if p.annotating {
		p.finishAnnot(false)
	}
	if p.win != nil {
		if r := windowPhysical(p.win.NativeHandle()); !r.Empty() {
			r = r.Inset(p.padPhys())
			p.phys = image.Rect(r.Min.X, r.Min.Y, r.Min.X+r.Dx(), r.Min.Y+r.Dy())
			if p.zoom > 0 {
				p.phys.Max.X = p.phys.Min.X + int(math.Round(float64(r.Dx())/p.zoom))
				p.phys.Max.Y = p.phys.Min.Y + int(math.Round(float64(r.Dy())/p.zoom))
			}
		}
		p.win.Destroy()
		p.win = nil
	}
	p.stopLive()
	p.mgr.closedPin(p)
	p.mgr.removePin(p)
}

func (p *pinWindow) view() {
	if !p.bgClear {
		p.bgClear = true
		uibg.Clear()
	}
	p.ensureSignals()
	root := ui.Box().
		Style(sty.Width(sty.Fill), sty.Height(sty.Fill), sty.Cursor(func() sty.CursorShape {
			if p.annotating {
				return sty.CursorCrosshair
			}
			return sty.CursorMove
		})).
		Focusable().
		OnKey(p.onKey).
		OnScroll(p.onScroll).
		OnHover(func(in bool) {
			if p.annotating {
				return
			}
			p.hover.Set(in)
			if p.win != nil {
				p.win.Invalidate()
			}
		}).
		OnPointer(p.pointer)
	root.Draw(func(painter *ui.Painter, r ui.Rect) {
		p.paint(painter, r)
	})
	root.Children(func() {
		ui.Show(p.hover, func() {
			if !p.clickThrough {
				p.hoverBar()
			}
		})
		ui.Show(p.menuOpen, p.menuPanel)
		ui.Show(p.renameOn, p.renameEditor)
		ui.Show(p.annotOn, p.annotBar)
		ui.Show(p.annotEditOn, p.annotTextEditor)
	})
}

func (p *pinWindow) ensureSignals() {
	if p.hover == nil {
		p.hover = ui.NewSignal(false)
	}
	if p.menuOpen == nil {
		p.menuOpen = ui.NewSignal(false)
	}
	if p.menuX == nil {
		p.menuX = ui.NewSignal(float32(0))
	}
	if p.menuY == nil {
		p.menuY = ui.NewSignal(float32(0))
	}
	if p.renameOn == nil {
		p.renameOn = ui.NewSignal(false)
	}
	if p.renameVal == nil {
		p.renameVal = ui.NewSignal("")
	}
	if p.annotOn == nil {
		p.annotOn = ui.NewSignal(false)
	}
	if p.annotTool == nil {
		p.annotTool = ui.NewSignal(toolRect)
	}
	if p.annotEditOn == nil {
		p.annotEditOn = ui.NewSignal(false)
	}
	if p.annotEditVal == nil {
		p.annotEditVal = ui.NewSignal("")
	}
	if p.zoom <= 0 {
		p.zoom = 1
	}
	if p.opacity <= 0 {
		p.opacity = 1
	}
	if p.thumbSrc.W <= 0 || p.thumbSrc.H <= 0 {
		p.thumbSrc = rectF{X: 0.2, Y: 0.2, W: 0.6, H: 0.6}
	}
}

func (p *pinWindow) paint(painter *ui.Painter, r ui.Rect) {
	if p.bmp == nil {
		return
	}
	bw, bh := p.bmp.Size()
	if bw == 0 || bh == 0 {
		return
	}
	var src ui.Rect
	if p.thumb {
		s := p.thumbSrc
		if s.W <= 0 || s.H <= 0 {
			s = rectF{X: 0, Y: 0, W: 1, H: 1}
		}
		src = ui.Rect{
			X: float32(s.X * float64(bw)),
			Y: float32(s.Y * float64(bh)),
			W: float32(s.W * float64(bw)),
			H: float32(s.H * float64(bh)),
		}
	} else {
		src = ui.Rect{W: float32(bw), H: float32(bh)}
	}
	inner := p.contentIn(r)
	p.shadow(painter, inner)
	painter.ImageRegion(p.bmp, src, inner)
	if p.annotating {
		p.annotPaint(painter, inner)
	}
	col := p.borderColor()
	painter.Border(inner, col, 1.5, 0)
	if p.hover.Peek() && !p.clickThrough {
		// A hover ring makes an already-pinned image read as interactive:
		// the cursor changes nothing else on a pin.
		painter.Border(ui.Rect{X: inner.X - 1, Y: inner.Y - 1, W: inner.W + 2, H: inner.H + 2},
			sty.RGBA(0, 170, 255, 0.55), 1.5, 0)
	}
	if p.locked {
		label := "锁定"
		layout := painter.ShapeText(label,
			sty.Of(sty.FontSize(10), sty.TextColor(sty.RGB(255, 255, 255))), 400)
		painter.Fill(ui.Rect{X: inner.X + 6, Y: inner.Y + 6, W: layout.Width + 10, H: layout.Height + 6},
			sty.RGBA(20, 20, 24, 0.72), 4)
		painter.Text(layout, inner.X+11, inner.Y+9, sty.RGB(255, 255, 255))
	}
}

// contentIn maps the window's DIP box to the image's, taking off the shadow
// margin. The margin is a physical-pixel constant, so it scales with the DPI.
func (p *pinWindow) contentIn(r ui.Rect) ui.Rect {
	pad := float32(pinPad)
	return ui.Rect{X: r.X + pad, Y: r.Y + pad,
		W: max(0, r.W-2*pad), H: max(0, r.H-2*pad)}
}

// shadow paints the soft drop shadow around the image. The window is
// transparent and the image fills its inner rect, so this is the only place
// that separates a pin from the app behind it.
func (p *pinWindow) shadow(painter *ui.Painter, inner ui.Rect) {
	// Concentric rounded rects approximate a blur without a shader: wider
	// rings are fainter, the innermost gives the dark edge under the image.
	const steps = 6
	for i := steps; i >= 1; i-- {
		spread := float32(i) * 1.5
		alpha := 0.05 + 0.03*float32(steps-i)
		rr := ui.Rect{X: inner.X - spread, Y: inner.Y - spread + float32(i)*0.4,
			W: inner.W + spread*2, H: inner.H + spread*2}
		painter.Fill(rr, sty.RGBA(0, 0, 0, alpha), 8)
	}
}

func (p *pinWindow) borderColor() sty.Color {
	if p.clickThrough {
		return sty.RGBA(46, 204, 113, 0.95)
	}
	if p.locked {
		return sty.RGBA(245, 178, 66, 0.95)
	}
	return p.mgr.groupColor(p.group)
}

func (p *pinWindow) hoverBar() {
	pad := p.padDIP()
	bar := ui.Row().
		Style(sty.Position(sty.Absolute), sty.Right(pad+6), sty.Top(pad+6),
			sty.Height(28), sty.PaddingX(4), sty.Gap(1),
			sty.Radius(6), sty.Background(sty.RGBA(28, 28, 32, 0.92)),
			sty.BorderWidth(1), sty.BorderColor(sty.RGBA(255, 255, 255, 0.16)),
			sty.Align(sty.Center))
	bar.Children(func() {
		if p.name != "" {
			ui.Text(p.name).
				Style(sty.PaddingX(6), sty.FontSize(11), sty.TextColor(sty.RGB(220, 222, 228)),
					sty.MaxWidth(96), sty.SingleLine(true))
		}
		p.button("复制", p.copyOriginal)
		p.button("标注", p.annotate)
		p.button("缩略", p.toggleThumb)
		p.button("保存", p.saveAs)
		if p.locked {
			p.button("解锁", p.toggleLock)
		} else {
			p.button("锁定", p.toggleLock)
		}
		if p.clickThrough {
			p.button("退出穿透", p.toggleClickThrough)
		} else {
			p.button("穿透", p.toggleClickThrough)
		}
		p.button("✕", p.close)
	})
}

// padDIP is the shadow margin in the window's DIP coordinates.
func (p *pinWindow) padDIP() float32 {
	return float32(pinPad)
}

// padPhys converts the shadow margin to physical pixels for the window's
// monitor, so the shadow keeps the same visual width at 125/150/200%.
func (p *pinWindow) padPhys() int {
	scale := monitorScale(image.Pt(p.phys.Min.X+p.phys.Dx()/2,
		p.phys.Min.Y+p.phys.Dy()/2))
	if p.win != nil {
		scale = windowScale(p.win.NativeHandle())
	}
	return int(math.Round(float64(pinPad) * scale))
}

func (p *pinWindow) button(label string, fn func()) {
	ui.Text(label).
		Style(sty.PaddingX(6), sty.PaddingY(4), sty.Radius(4),
			sty.FontSize(11), sty.TextColor(sty.RGB(255, 255, 255)),
			sty.Hover(sty.Background(sty.RGBA(255, 255, 255, 0.14))), uimotion.Colors()).
		OnClick(fn)
}

func (p *pinWindow) menuPanel() {
	panel := ui.Box().
		Style(sty.Position(sty.Absolute), sty.Left(p.menuX), sty.Top(p.menuY),
			sty.Width(168), sty.Padding(4), sty.Radius(8),
			sty.Background(sty.RGB(32, 33, 38)),
			sty.BorderWidth(1), sty.BorderColor(sty.RGBA(255, 255, 255, 0.14)),
			sty.Shadow(sty.BoxShadow{Y: 8, Blur: 20, Color: sty.RGBA(0, 0, 0, 0.3)}))
	panel.Children(func() {
		p.menuItem("复制原图", p.copyOriginal)
		p.menuItem("带标注复制", p.copyMarked)
		p.menuItem("另存为…", p.saveAs)
		p.menuItem("标注 (Space)", p.annotate)
		if p.thumb {
			p.menuItem("恢复完整贴图 (R)", p.toggleThumb)
		} else {
			p.menuItem("缩略图 (R)", p.toggleThumb)
		}
		if p.clickThrough {
			p.menuItem("退出鼠标穿透", p.toggleClickThrough)
		} else {
			p.menuItem("鼠标穿透", p.toggleClickThrough)
		}
		if p.locked {
			p.menuItem("解锁 (L)", p.toggleLock)
		} else {
			p.menuItem("锁定 (L)", p.toggleLock)
		}
		p.menuItem("关闭", p.close)
	})
}

func (p *pinWindow) menuItem(label string, fn func()) {
	ui.Text(label).
		Style(sty.Width(sty.Fill), sty.PaddingX(8), sty.PaddingY(6), sty.Radius(4),
			sty.FontSize(12), sty.TextColor(sty.RGB(232, 234, 240)),
			sty.Hover(sty.Background(sty.RGBA(255, 255, 255, 0.10))),
			sty.Cursor(sty.CursorPointer), uimotion.Colors()).
		OnClick(func() {
			p.menuOpen.Set(false)
			fn()
		})
}

func (p *pinWindow) renameEditor() {
	in := ui.TextInput(p.renameVal)
	in.Style(sty.Position(sty.Absolute), sty.Left(6), sty.Top(6),
		sty.Width(180), sty.Height(28), sty.PaddingX(6), sty.Radius(5),
		sty.Background(sty.RGB(252, 252, 252)),
		sty.BorderWidth(1), sty.BorderColor(sty.RGBA(0, 120, 212, 0.9)),
		sty.FontSize(12), sty.TextColor(sty.RGB(28, 30, 34)))
	in.Placeholder("贴图名称")
	in.OnSubmit(func() {
		p.name = strings.TrimSpace(p.renameVal.Get())
		p.renameOn.Set(false)
		p.saveSoon()
	})
	in.OnTextKey(func(k ui.TextKey) bool {
		if k.Key == ui.KeyEscape {
			p.renameOn.Set(false)
			return true
		}
		return false
	})
	time.AfterFunc(10*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			if p.win != nil {
				in.Focus()
			}
		})
	})
}

func (p *pinWindow) pointer(ev ui.PointerEvent) {
	if p.annotating {
		p.annotPointer(ev)
		return
	}
	if ev.Kind == ui.PointerPress {
		if p.win != nil {
			p.win.Focus()
		}
		if p.menuOpen.Peek() {
			p.menuOpen.Set(false)
		}
	}
	if ev.Button == 0 && ev.Kind == ui.PointerPress && ev.Clicks >= 2 {
		if ev.Mods&ui.Shift != 0 {
			p.toggleThumb()
			return
		}
		p.toggleLock()
		return
	}
	if ev.Button == 0 && ev.Kind == ui.PointerPress {
		p.dragStart = ui.Point{X: ev.X, Y: ev.Y}
		// In thumbnail mode Shift+drag pans the crop; a plain drag moves
		// the window, like the full-size pin.
		if !(p.thumb && ev.Mods&ui.Shift != 0) {
			p.startWindowDrag()
		}
	}
	if ev.Button == 0 && p.dragMove {
		switch ev.Kind {
		case ui.PointerMove:
			p.moveWindowDrag()
		case ui.PointerRelease, ui.PointerCancel:
			p.endWindowDrag()
		}
	}
	if p.clickThrough {
		return
	}
	if ev.Button == 1 {
		if p.thumb {
			pad := p.padDIP()
			iw, ih := p.contentDIP()
			px := clampFloat(float64(ev.X-pad), 0, iw)
			py := clampFloat(float64(ev.Y-pad), 0, ih)
			switch ev.Kind {
			case ui.PointerPress:
				p.dragThumb = true
				p.dragStart = ui.Point{X: float32(px), Y: float32(py)}
				p.startSrc = p.thumbSrc
				p.thumbSrc = rectF{X: px, Y: py}
			case ui.PointerMove:
				if p.dragThumb {
					p.thumbSrc = normalize(float64(p.dragStart.X), float64(p.dragStart.Y),
						px, py)
				}
			case ui.PointerRelease:
				if p.dragThumb {
					p.dragThumb = false
					r := p.thumbSrc
					w, h := p.contentDIP()
					if r.W < 8 || r.H < 8 {
						p.thumbSrc = p.startSrc
					} else {
						p.thumbSrc = rectF{X: r.X / float64(w), Y: r.Y / float64(h),
							W: r.W / float64(w), H: r.H / float64(h)}
						p.thumbSrc = clampFrac(p.thumbSrc)
					}
					p.syncWindow()
				}
			}
			return
		}
		if ev.Kind == ui.PointerPress {
			p.menuX.Set(ev.X)
			p.menuY.Set(ev.Y)
			p.menuOpen.Set(true)
		}
		return
	}
	if ev.Button == 2 && ev.Kind == ui.PointerPress {
		p.resetZoom()
		return
	}
	if ev.Button == 0 && ev.Kind == ui.PointerMove && !p.locked && !p.thumb && !p.dragMove {
		dir := 0
		if ev.X-p.dragStart.X > 6 {
			dir = 1
		} else if ev.X-p.dragStart.X < -6 {
			dir = -1
		}
		if dir != 0 {
			if p.shakeDir != 0 && dir != p.shakeDir && time.Since(p.shakeAt) < 700*time.Millisecond {
				p.shakeN++
				if p.shakeN >= 3 {
					p.shakeN = 0
					p.mgr.keepOnlyPin(p)
				}
			}
			p.shakeDir = dir
			p.shakeAt = time.Now()
			p.dragStart.X = ev.X
		}
	}
	if ev.Mods&ui.Shift != 0 && p.thumb {
		pad := p.padDIP()
		iw, ih := p.contentDIP()
		px := clampFloat(float64(ev.X-pad), 0, iw)
		py := clampFloat(float64(ev.Y-pad), 0, ih)
		switch ev.Kind {
		case ui.PointerPress:
			p.dragPan = true
			p.dragStart = ui.Point{X: float32(px), Y: float32(py)}
			p.startSrc = p.thumbSrc
		case ui.PointerMove:
			if p.dragPan {
				w, h := p.contentDIP()
				dx := (px - float64(p.dragStart.X)) / float64(w) * p.startSrc.W
				dy := (py - float64(p.dragStart.Y)) / float64(h) * p.startSrc.H
				p.thumbSrc = clampFrac(rectF{X: p.startSrc.X - dx, Y: p.startSrc.Y - dy,
					W: p.startSrc.W, H: p.startSrc.H})
				p.win.Invalidate()
			}
		case ui.PointerRelease:
			p.dragPan = false
		}
	}
}

// startWindowDrag begins a manual move. mygo's DragWindow only moves a node
// that takes no press of its own, and the pin needs presses for its menu and
// gestures, so the window follows the pointer here instead.
func (p *pinWindow) startWindowDrag() {
	if p.locked || p.clickThrough || p.win == nil || p.dragMove {
		return
	}
	r := windowPhysical(p.win.NativeHandle())
	cur, err := CursorPos()
	if r.Empty() || err != nil {
		return
	}
	p.dragMove = true
	p.dragWinStart = r
	p.dragCursor = cur
}

func (p *pinWindow) moveWindowDrag() {
	if !p.dragMove || p.win == nil {
		return
	}
	cur, err := CursorPos()
	if err != nil {
		return
	}
	dx, dy := cur.X-p.dragCursor.X, cur.Y-p.dragCursor.Y
	if dx == 0 && dy == 0 {
		return
	}
	next := p.dragWinStart.Add(image.Pt(dx, dy))
	setWindowPhysical(p.win.NativeHandle(), next)
	p.dragWinStart = next
	p.dragCursor = cur
	pad := p.padPhys()
	p.phys = image.Rect(next.Min.X+pad, next.Min.Y+pad,
		next.Min.X+pad+int(math.Round(float64(next.Dx()-2*pad)/p.zoom)),
		next.Min.Y+pad+int(math.Round(float64(next.Dy()-2*pad)/p.zoom)))
	p.win.Invalidate()
	p.trackShake(dx)
}

// trackShake keeps the shake-to-keep-only-pins gesture: the window follows
// the pointer, so the gesture reads the pointer's own direction changes.
func (p *pinWindow) trackShake(dx int) {
	if absInt(dx) <= 6 {
		return
	}
	dir := 1
	if dx < 0 {
		dir = -1
	}
	if p.shakeDir != 0 && dir != p.shakeDir && time.Since(p.shakeAt) < 700*time.Millisecond {
		p.shakeN++
		if p.shakeN >= 3 {
			p.shakeN = 0
			if p.mgr != nil {
				p.mgr.keepOnlyPin(p)
			}
		}
	}
	p.shakeDir = dir
	p.shakeAt = time.Now()
}

func (p *pinWindow) endWindowDrag() {
	if !p.dragMove {
		return
	}
	p.dragMove = false
	p.saveSoon()
}

func (p *pinWindow) windowDIP() (float64, float64) {
	if p.win == nil {
		return 1, 1
	}
	w, h := p.win.Size()
	return math.Max(1, float64(w)), math.Max(1, float64(h))
}

// contentDIP is the image's size in the window's DIP coordinates.
func (p *pinWindow) contentDIP() (float64, float64) {
	w, h := p.windowDIP()
	pad := float64(p.padDIP())
	return math.Max(1, w-2*pad), math.Max(1, h-2*pad)
}

func (p *pinWindow) onKey(k ui.KeyEvent) bool {
	if p.clickThrough {
		return false
	}
	if p.annotating {
		return p.annotKey(k)
	}
	if k.Mods&ui.Ctrl != 0 {
		switch k.Key {
		case ui.KeyC:
			p.copyMarked()
			return true
		case ui.KeyS:
			p.saveAs()
			return true
		case ui.KeyW:
			p.close()
			return true
		}
		return false
	}
	if k.Mods&ui.Alt != 0 {
		if k.Key == ui.KeyW {
			p.toggleLiveSource()
			return true
		}
		return false
	}
	switch k.Key {
	case ui.KeySpace:
		p.annotate()
	case ui.KeyR:
		p.toggleThumb()
	case ui.KeyG:
		p.cycleGroup()
	case ui.KeyL:
		p.toggleLock()
	case ui.KeyT:
		p.top = !p.top
		p.syncWindow()
	case ui.KeyV:
		p.mgr.keepOnlyPin(p)
	case ui.KeyH:
		p.marksHidden = !p.marksHidden
		p.applyDisplay()
	case ui.KeyF2:
		p.renamePrompt()
	case ui.KeyTab:
		p.mgr.cyclePin(p, k.Mods&ui.Shift != 0)
	case ui.KeyDelete, ui.KeyBackspace:
		if !p.locked {
			p.close()
		}
	case ui.KeyLeft:
		p.nudge(-1, 0)
	case ui.KeyRight:
		p.nudge(1, 0)
	case ui.KeyUp:
		p.nudge(0, -1)
	case ui.KeyDown:
		p.nudge(0, 1)
	case ui.Key1, ui.Key2, ui.Key3, ui.Key4, ui.Key5, ui.Key6, ui.Key7, ui.Key8, ui.Key0:
		p.transform(int(k.Key - ui.Key0))
	default:
		return false
	}
	return true
}

func (p *pinWindow) onScroll(ev ui.ScrollEvent) bool {
	if p.clickThrough || p.img == nil {
		return true
	}
	if p.annotating {
		return true
	}
	switch {
	case ev.Mods&ui.Ctrl != 0:
		p.opacity = clampFloat(p.opacity-float64(ev.DY)*0.02, 0.15, 1)
		p.syncWindow()
	case ev.Mods&ui.Alt != 0:
		p.zoom = clampFloat(p.zoom+math.Copysign(0.01, float64(ev.DY)), 0.1, 8)
		p.syncWindow()
	case p.thumb:
		scale := 1 + math.Copysign(0.06, float64(ev.DY))
		p.zoomThumb(scale)
	default:
		step := 0.05
		if ev.DY > 0 {
			step = -0.05
		}
		p.zoom = clampFloat(p.zoom+step, 0.1, 8)
		p.syncWindow()
	}
	return true
}

func (p *pinWindow) nudge(dx, dy int) {
	if p.locked || p.win == nil {
		return
	}
	p.phys = p.phys.Add(image.Pt(dx, dy))
	setWindowPhysical(p.win.NativeHandle(), p.displayRect())
	p.win.Invalidate()
	p.saveSoon()
}

func (p *pinWindow) zoomThumb(scale float64) {
	s := p.thumbSrc
	cx, cy := s.X+s.W/2, s.Y+s.H/2
	w := clampFloat(s.W/scale, 0.05, 1)
	h := clampFloat(s.H/scale, 0.05, 1)
	p.thumbSrc = clampFrac(rectF{X: cx - w/2, Y: cy - h/2, W: w, H: h})
	p.win.Invalidate()
}

func (p *pinWindow) resetZoom() {
	p.zoom = 1
	b := p.img.Bounds()
	p.phys = image.Rect(p.phys.Min.X, p.phys.Min.Y, p.phys.Min.X+b.Dx(), p.phys.Min.Y+b.Dy())
	p.opacity = 1
	p.thumb = false
	p.syncWindow()
}

func (p *pinWindow) toggleThumb() {
	if p.thumb {
		p.thumb = false
		if !p.fullPhys.Empty() {
			p.phys = p.fullPhys
		}
	} else {
		p.fullPhys = image.Rect(p.phys.Min.X, p.phys.Min.Y,
			p.phys.Min.X+int(float64(p.phys.Dx())*p.zoom),
			p.phys.Min.Y+int(float64(p.phys.Dy())*p.zoom))
		p.thumb = true
	}
	p.syncWindow()
}

func (p *pinWindow) toggleLock() {
	p.locked = !p.locked
	if p.win != nil {
		p.win.SetMovable(!p.locked)
	}
	p.syncWindow()
}

func (p *pinWindow) toggleClickThrough() {
	p.clickThrough = !p.clickThrough
	p.syncWindow()
}

func (p *pinWindow) transform(key int) {
	if p.locked || p.img == nil {
		return
	}
	var next *image.RGBA
	if key == 0 && p.capture != nil {
		next = cloneRGBA(p.capture)
	} else {
		next = pinTransform(p.img, key)
	}
	if next == nil {
		return
	}
	p.setImage(next)
	p.orig = next
	p.baseAnnot = next
	p.annots = nil
	p.marksHidden = false
	b := next.Bounds()
	p.phys = image.Rect(p.phys.Min.X, p.phys.Min.Y, p.phys.Min.X+b.Dx(),
		p.phys.Min.Y+b.Dy())
	p.syncWindow()
}

// setImage swaps the displayed bitmap without moving the pin. Callers that
// change the aspect ratio update phys themselves.
func (p *pinWindow) setImage(img *image.RGBA) {
	p.img = img
	p.bmp = ui.NewBitmap(img)
	if p.win != nil {
		p.win.Invalidate()
	}
}

// applyAnnotations bakes marks in image-pixel coordinates, keeping the
// previous bitmap so H can hide them again.
func (p *pinWindow) applyAnnotations(marks []annotation) {
	if p.img == nil || len(marks) == 0 {
		return
	}
	base := p.img
	if p.baseAnnot == nil {
		p.baseAnnot = base
	}
	img := cloneRGBA(base)
	r := rectF{X: 0, Y: 0, W: float64(img.Rect.Dx()), H: float64(img.Rect.Dy())}
	drawExportAnnotations(img, marks, r, 1, 1)
	p.annots = cloneAnnotations(marks)
	p.img = img
	p.bmp = ui.NewBitmap(img)
	p.marksHidden = false
	if p.win != nil {
		p.win.Invalidate()
	}
	p.saveSoon()
}

func (p *pinWindow) applyDisplay() {
	if p.baseAnnot == nil {
		return
	}
	if p.marksHidden {
		p.img = p.baseAnnot
	} else {
		img := cloneRGBA(p.baseAnnot)
		r := rectF{X: 0, Y: 0, W: float64(img.Rect.Dx()), H: float64(img.Rect.Dy())}
		drawExportAnnotations(img, p.annots, r, 1, 1)
		p.img = img
	}
	p.bmp = ui.NewBitmap(p.img)
	if p.win != nil {
		p.win.Invalidate()
	}
}

func (p *pinWindow) cycleGroup() {
	p.group = (p.group + 1) % len(p.mgr.groups)
	p.syncWindow()
	p.toast("贴图组：" + p.mgr.groups[p.group].Name)
}

func (p *pinWindow) renamePrompt() {
	p.mgr.renamePin(p)
}

func (p *pinWindow) annotate() {
	if p.img == nil {
		return
	}
	p.beginAnnot()
}

func (p *pinWindow) copyOriginal() {
	if p.orig != nil {
		if err := writeImageToClipboard(p.orig); err != nil {
			log.Printf("shot: pin clipboard: %v", err)
			p.toast("复制失败")
			return
		}
		p.toast("已复制原图")
	}
}

func (p *pinWindow) copyMarked() {
	if p.img == nil {
		return
	}
	if err := writeImageToClipboard(p.img); err != nil {
		log.Printf("shot: pin clipboard: %v", err)
		p.toast("复制失败")
		return
	}
	p.toast("已复制")
}

func (p *pinWindow) saveAs() {
	if p.img == nil || p.mgr == nil {
		return
	}
	dir := p.mgr.opts.DataDir
	if dir == "" {
		dir = defaultShotDir()
	}
	path, err := savePNG(dir, p.img)
	if err != nil {
		log.Printf("shot: pin save: %v", err)
		p.toast("保存失败")
		return
	}
	p.toast("已保存 " + path)
}

func (p *pinWindow) toast(text string) {
	if p.mgr != nil && p.mgr.send != nil {
		_ = p.mgr.send(protoToast(text))
	}
}

func (p *pinWindow) state() pinState {
	b := image.Rectangle{}
	if p.img != nil {
		b = p.img.Bounds()
	}
	return pinState{
		ID:       p.id,
		X:        p.phys.Min.X,
		Y:        p.phys.Min.Y,
		W:        b.Dx(),
		H:        b.Dy(),
		Zoom:     p.zoom,
		Opacity:  p.opacity,
		Group:    p.group,
		Name:     p.name,
		Top:      p.top,
		Locked:   p.locked,
		Thumb:    p.thumb,
		ThumbX:   p.thumbSrc.X,
		ThumbY:   p.thumbSrc.Y,
		ThumbW:   p.thumbSrc.W,
		ThumbH:   p.thumbSrc.H,
		LiveHWND: uint64(p.liveHwnd),
	}
}

func (p *pinWindow) saveSoon() {
	if p.mgr != nil {
		p.mgr.saveSoon()
	}
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func clampFrac(r rectF) rectF {
	w := clampFloat(r.W, 0.02, 1)
	h := clampFloat(r.H, 0.02, 1)
	x := clampFloat(r.X, 0, 1-w)
	y := clampFloat(r.Y, 0, 1-h)
	return rectF{X: x, Y: y, W: w, H: h}
}

func groupColorOf(c color.RGBA) sty.Color {
	return sty.RGBA(c.R, c.G, c.B, 0.95)
}

func pinLabel(parts ...string) string {
	var out []string
	for _, s := range parts {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, " · ")
}

func newPinID() int64 { return time.Now().UnixNano() }

func (p *pinWindow) startLive() {
	if p.liveHwnd == 0 || p.liveStop == nil {
		return
	}
	p.liveGen++
	gen := p.liveGen
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-p.liveStop:
				return
			case <-ticker.C:
				img := captureWindowImage(p.liveHwnd)
				if img == nil {
					continue
				}
				mygo.RunOnMain(func() {
					if gen != p.liveGen || p.win == nil || p.livePause {
						return
					}
					r := windowPhysical(p.liveHwnd)
					if r.Empty() {
						return
					}
					p.phys = r
					p.setImage(img)
					p.syncWindow()
				})
			}
		}
	}()
}

func (p *pinWindow) stopLive() {
	if p.liveStop != nil {
		close(p.liveStop)
		p.liveStop = nil
	}
}

func (p *pinWindow) toggleLiveSource() {
	if p.liveHwnd == 0 {
		p.toast("该贴图不是窗口贴图")
		return
	}
	p.livePause = !p.livePause
	if p.livePause {
		p.toast("已暂停同步")
	} else {
		p.toast("恢复窗口同步")
	}
}

func (p *pinWindow) String() string {
	return fmt.Sprintf("pin#%d %s", p.id, p.name)
}

func (p *pinWindow) logState() {
	log.Printf("shot: pin %s at %v", p, p.displayRect())
}
