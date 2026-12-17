//go:build !noscreencapture

package shot

import (
	"fmt"
	"image"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo"
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
)

// longSession is the state of one long-screenshot capture. Frames are physical
// pixels; cropTop/cropBottom are also physical, measured along the scroll axis.
type longSession struct {
	st         *stitcher
	rect       rectF
	phys       image.Rectangle
	horizontal bool
	cropTop    int
	cropBottom int
	busy       bool
	auto       bool
	status     string
	pointer    ui.Point
}

func (o *overlay) applyScrollHint(text string) {
	if o.long == nil {
		return
	}
	if text == "" {
		return
	}
	if !strings.Contains(o.long.status, text) {
		o.long.status = strings.TrimSpace(o.long.status + " · " + text)
	}
	o.canvas.Repaint()
}

func (o *overlay) startLong() {
	o.startLongAxis(false)
}

func (o *overlay) startLongAxis(horizontal bool) {
	if o.sel.empty() || o.bmp == nil || o.mgr == nil {
		return
	}
	r, img := o.cropRect()
	if img == nil {
		return
	}
	phys := r.Add(o.phys.Min)
	st := newStitcher(img, horizontal)
	if st == nil {
		return
	}
	o.long = &longSession{st: st, rect: o.sel, phys: phys, horizontal: horizontal}
	o.longBmp = ui.NewBitmap(st.Canvas())
	o.longDrag = 0
	o.long.status = "滚轮滚动页面继续拼接 · A 自动 · J/K 裁剪 · Enter 复制"
	if o.mgr != nil && o.mgr.send != nil {
		_ = o.mgr.send(proto.Msg{
			T: proto.TUiaScroll,
			X: phys.Min.X + phys.Dx()/2,
			Y: phys.Min.Y + phys.Dy()/2,
		})
	}
	o.hasSel.Set(false)
	o.canvas.Repaint()
}

func (o *overlay) handleLongKey(k ui.KeyEvent) bool {
	ctrl := k.Mods&ui.Ctrl != 0
	if ctrl && k.Key == ui.KeyS {
		o.finishLong("save")
		return true
	}
	if ctrl && k.Key == ui.KeyT {
		o.finishLong("pin")
		return true
	}
	switch k.Key {
	case ui.KeyEscape:
		o.cancelLong()
	case ui.KeyEnter:
		o.finishLong("copy")
	case ui.KeyJ:
		o.longCrop(ui.KeyJ)
	case ui.KeyK:
		o.longCrop(ui.KeyK)
	case ui.KeyA:
		o.toggleLongAuto()
	default:
		return false
	}
	return true
}

func (o *overlay) cancelLong() {
	if o.long == nil {
		return
	}
	o.long.auto = false
	o.long = nil
	o.longBmp = nil
	o.hasSel.Set(true)
	o.canvas.Repaint()
}

// onScroll keeps native scrolling in the target app: the wheel notch is
// posted to the window under the selection, then one frame is grabbed after
// the page settles. Returning true stops mygo from moving this overlay.
func (o *overlay) onScroll(ev ui.ScrollEvent) bool {
	l := o.long
	if l == nil {
		if !o.hasSel.Peek() || ev.DY == 0 {
			return false
		}
		step := 1.0
		if ev.DY > 0 {
			step = -1
		}
		if o.selAnnot >= 0 && o.selAnnot < len(o.annots) {
			a := &o.annots[o.selAnnot]
			base := a.stroke
			if base <= 0 {
				base = float64(o.markWidth())
			}
			a.stroke = max(1.0, min(24.0, base+step))
			o.toast("粗细 " + itoa(int(a.stroke)))
			o.canvas.Repaint()
			return true
		}
		width := float64(o.markWidth()) + step
		o.stroke = max(1.0, min(24.0, width))
		o.canvas.Repaint()
		return true
	}
	if ev.DY == 0 && ev.DX == 0 {
		return true
	}
	down := ev.DY > 0
	if math.Abs(float64(ev.DX)) > math.Abs(float64(ev.DY)) {
		down = ev.DX > 0
	}
	o.longWheel(down, false)
	return true
}

func (o *overlay) longWheel(down, auto bool) {
	l := o.long
	if l == nil || l.busy {
		return
	}
	if l.st.frames == 1 && l.status != "" {
		l.status = ""
	}
	hwnd := o.longWheelTarget()
	x := int32(l.phys.Min.X + l.phys.Dx()/2)
	y := int32(l.phys.Min.Y + l.phys.Dy()/2)
	if hwnd != 0 {
		forwardWheel(hwnd, x, y, down)
	}
	o.longCapture(120*time.Millisecond, func(status StitchStatus) {
		if status == StitchOK && auto && l.auto {
			time.AfterFunc(320*time.Millisecond, func() {
				mygo.RunOnMain(func() { o.longWheel(true, true) })
			})
		}
		if status != StitchOK && auto {
			l.auto = false
		}
	})
}

func (o *overlay) longWheelTarget() uintptr {
	if o.selSource != nil && o.selSource.HWND != 0 {
		return o.selSource.HWND
	}
	if len(o.targets) == 0 {
		o.refreshTargets()
	}
	cx := float32(o.sel.X + o.sel.W/2)
	cy := float32(o.sel.Y + o.sel.H/2)
	if idx := pickSnapTarget(o.targets, cx, cy); idx >= 0 {
		o.selSource = &o.targets[idx]
		return o.targets[idx].HWND
	}
	return 0
}

// longCapture hides this overlay so the desktop frame contains the page, not
// the preview, then shows it again on the main thread.
func (o *overlay) longCapture(delay time.Duration, done func(StitchStatus)) {
	l := o.long
	if l == nil || l.busy {
		return
	}
	l.busy = true
	if o.win != nil {
		o.win.Hide()
	}
	time.AfterFunc(delay, func() {
		mygo.RunOnMain(func() { o.longCaptureNow(done) })
	})
}

func (o *overlay) longCaptureNow(done func(StitchStatus)) {
	l := o.long
	if l == nil {
		return
	}
	sc, err := captureMonitor()
	if o.win != nil && !o.closed {
		o.win.Show()
		o.win.Focus()
		o.canvas.Focus()
	}
	if err != nil || sc == nil {
		l.busy = false
		l.status = "抓取画面失败"
		o.canvas.Repaint()
		if done != nil {
			done(StitchFailed)
		}
		return
	}
	r := l.phys.Sub(sc.phys.Min)
	frame := image.Rect(0, 0, 0, 0)
	if r.In(image.Rect(0, 0, sc.phys.Dx(), sc.phys.Dy())) {
		frame = image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Max.Y)
	}
	var img *image.RGBA
	if !frame.Empty() {
		img = cropRGBA(sc.img, frame)
	}
	status := StitchFailed
	if img != nil {
		var dy int
		status, dy = l.st.Add(img)
		switch status {
		case StitchOK:
			l.status = fmt.Sprintf("已拼 %d px · %d 帧%s", l.st.Height(), l.st.Frames(), dyLabel(dy))
			o.longBmp = ui.NewBitmap(l.st.Preview())
		case StitchStatic:
			l.status = "画面没有变化，滚慢一点"
		case StitchFailed:
			l.status = "拼接失败，滚慢一点"
		case StitchLimit:
			l.status = fmt.Sprintf("已达长截图内存上限（%d MB）", stitchMaxBytes>>20)
			l.auto = false
		}
	} else {
		l.status = "选区已离开当前屏幕"
	}
	l.busy = false
	o.canvas.Repaint()
	if done != nil {
		done(status)
	}
}

func dyLabel(dy int) string {
	if dy == 0 {
		return ""
	}
	if dy > 0 {
		return fmt.Sprintf(" (+%d)", dy)
	}
	return fmt.Sprintf(" (%d)", dy)
}

func (o *overlay) toggleLongAuto() {
	l := o.long
	if l == nil {
		return
	}
	if l.auto {
		l.auto = false
		l.status = "已停止自动滚动"
		o.canvas.Repaint()
		return
	}
	l.auto = true
	l.status = "自动滚动中… 再按 A 停止"
	o.canvas.Repaint()
	o.longWheel(true, true)
}

func (o *overlay) longCrop(key ui.Key) {
	l := o.long
	if l == nil {
		return
	}
	step := int(40 * math.Max(1, o.scaleY()))
	if l.horizontal {
		step = int(40 * math.Max(1, o.scaleX()))
	}
	h := o.longAxisLen()
	if key == ui.KeyJ {
		l.cropTop = min(h-l.cropBottom-step, l.cropTop+step)
	} else {
		l.cropBottom = min(h-l.cropTop-step, l.cropBottom+step)
	}
	l.cropTop = max(0, l.cropTop)
	l.cropBottom = max(0, l.cropBottom)
	l.status = fmt.Sprintf("裁剪：开头 %d px / 结尾 %d px（J/K 继续，拖线可调）", l.cropTop, l.cropBottom)
	o.canvas.Repaint()
}

func (o *overlay) longAxisLen() int {
	if o.long == nil {
		return 0
	}
	// The canvas grows along its height, also when stitching horizontally:
	// frames are rotated before they are appended.
	return o.long.st.Height()
}

func (o *overlay) longImage() *image.RGBA {
	l := o.long
	if l == nil {
		return nil
	}
	img := l.st.Canvas()
	if img == nil {
		return nil
	}
	b := img.Bounds()
	r := b
	if l.horizontal {
		r = image.Rect(min(l.cropTop, b.Dx()-1), 0, max(0, b.Dx()-l.cropBottom), b.Dy())
	} else {
		r = image.Rect(0, min(l.cropTop, b.Dy()-1), b.Dx(), max(0, b.Dy()-l.cropBottom))
	}
	if r.Empty() {
		return img
	}
	return cropRGBA(img, r)
}

func (o *overlay) finishLong(mode string) {
	img := o.longImage()
	if img == nil {
		return
	}
	l := o.long
	app, title := o.sourceMeta()
	phys := image.Rect(l.phys.Min.X, l.phys.Min.Y,
		l.phys.Min.X+img.Bounds().Dx(), l.phys.Min.Y+img.Bounds().Dy())
	switch mode {
	case "save":
		if err := o.saveImageFile(img); err != nil {
			o.toast(err.Error())
			return
		}
	case "pin":
		o.mgr.addPin(img, phys)
	default:
		if err := writeImageToClipboard(img); err != nil {
			o.toast("复制失败")
			return
		}
	}
	if o.mgr.hist != nil {
		o.mgr.hist.addShot(img, phys, app, title)
	}
	o.finish()
}

func (o *overlay) saveImageFile(img *image.RGBA) error {
	dir := defaultShotDir()
	if o.mgr != nil && o.mgr.opts.DataDir != "" {
		dir = o.mgr.opts.DataDir
	}
	path, err := savePNG(dir, img)
	if err != nil {
		return err
	}
	o.toast("已保存 " + path)
	return nil
}

// longLayout maps the stitched canvas into the overlay for display and for
// the draggable crop lines.
func (o *overlay) longLayout(r ui.Rect) (ui.Rect, float32) {
	l := o.long
	if l == nil || l.st == nil {
		return ui.Rect{}, 1
	}
	cw, ch := o.longBmp.Size()
	maxW := r.W - 100
	maxH := r.H - 150
	if maxW <= 0 || maxH <= 0 {
		return ui.Rect{}, 1
	}
	scale := min(float32(maxW)/float32(cw), float32(maxH)/float32(ch))
	scale = min(1, scale)
	dw, dh := float32(cw)*scale, float32(ch)*scale
	return ui.Rect{X: (r.W - dw) / 2, Y: 70, W: dw, H: dh}, scale
}

func (o *overlay) drawLong(p *ui.Painter, r ui.Rect) {
	l := o.long
	if l == nil || o.longBmp == nil {
		return
	}
	p.Fill(ui.Rect{W: r.W, H: r.H}, sty.RGBA(16, 17, 20, 0.92), 0)
	dst, scale := o.longLayout(r)
	bw, bh := o.longBmp.Size()
	p.ImageRegion(o.longBmp, ui.Rect{W: float32(bw), H: float32(bh)}, dst)
	p.Border(dst, sty.RGBA(255, 255, 255, 0.25), 1, 0)

	if l.horizontal {
		x0 := dst.X + float32(l.cropTop)*scale
		x1 := dst.X + dst.W - float32(l.cropBottom)*scale
		drawCropLine(p, ui.Rect{X: x0, Y: dst.Y, W: 1, H: dst.H}, true)
		drawCropLine(p, ui.Rect{X: x1, Y: dst.Y, W: 1, H: dst.H}, true)
	} else {
		y0 := dst.Y + float32(l.cropTop)*scale
		drawCropLine(p, ui.Rect{X: dst.X, Y: y0, W: dst.W, H: 1}, false)
		drawCropLine(p, ui.Rect{X: dst.X, Y: dst.Y + dst.H - float32(l.cropBottom)*scale, W: dst.W, H: 1}, false)
	}
	if o.longDrag != 0 {
		o.drawLongLoupe(p, dst, scale)
	}
	title := "长截图"
	layout := p.ShapeText(title, sty.Of(sty.FontSize(14), sty.TextColor(overlayWhite)), 400)
	p.Text(layout, dst.X, 26, overlayWhite)
	info := fmt.Sprintf("已拼 %d px · %d 帧 · 显示比例 %.0f%%", o.longAxisLen(), l.st.Frames(), scale*100)
	infoLayout := p.ShapeText(info, sty.Of(sty.FontSize(11), sty.TextColor(sty.RGBA(180, 184, 194, 1))), 500)
	p.Text(infoLayout, dst.X, 48, overlayWhite)
	hint := "滚轮继续 · A 自动 · J 裁开头 · K 裁结尾 · 拖线微调 · Enter 复制 · Ctrl+S 保存 · Ctrl+T 贴图 · Esc 取消"
	hl := p.ShapeText(hint, sty.Of(sty.FontSize(11), sty.TextColor(overlayWhite)), r.W-80)
	p.Fill(ui.Rect{X: 30, Y: r.H - 44, W: hl.Width + 20, H: hl.Height + 14},
		sty.RGBA(0, 0, 0, 0.6), 6)
	p.Text(hl, 40, r.H-37, overlayWhite)
	if l.status != "" {
		sl := p.ShapeText(l.status, sty.Of(sty.FontSize(12), sty.TextColor(overlayWhite)), r.W-100)
		p.Fill(ui.Rect{X: 30, Y: 82, W: sl.Width + 20, H: sl.Height + 10},
			sty.RGBA(0, 0, 0, 0.55), 5)
		p.Text(sl, 40, 87, overlayWhite)
	}
}

// drawLongLoupe shows a 2x patch around the crop line being dragged, with a
// crosshair on the exact seam, so a one-pixel overshoot is easy to spot.
func (o *overlay) drawLongLoupe(p *ui.Painter, dst ui.Rect, scale float32) {
	l := o.long
	if l == nil || o.longBmp == nil || o.win == nil || scale <= 0 {
		return
	}
	bw, bh := o.longBmp.Size()
	cx := int((l.pointer.X - dst.X) / scale)
	cy := int((l.pointer.Y - dst.Y) / scale)
	if l.horizontal {
		if o.longDrag == 1 {
			cx = l.cropTop
		} else {
			cx = bw - l.cropBottom
		}
	} else {
		if o.longDrag == 1 {
			cy = l.cropTop
		} else {
			cy = bh - l.cropBottom
		}
	}
	const view = 120.0
	const srcSide = 60.0
	x0 := clampFloat(float64(cx)-srcSide/2, 0, max(0, float64(bw)-srcSide))
	y0 := clampFloat(float64(cy)-srcSide/2, 0, max(0, float64(bh)-srcSide))
	winW, winH := o.win.Size()
	lx := float64(l.pointer.X) + 18
	ly := float64(l.pointer.Y) + 18
	if lx+view+8 > float64(winW) {
		lx = float64(l.pointer.X) - view - 18
	}
	if ly+view+8 > float64(winH) {
		ly = float64(l.pointer.Y) - view - 18
	}
	lx = clampFloat(lx, 8, max(8, float64(winW)-view-8))
	ly = clampFloat(ly, 8, max(8, float64(winH)-view-8))
	fx, fy := float32(lx), float32(ly)
	fw := float32(view)
	p.Fill(ui.Rect{X: fx + 5, Y: fy + 5, W: fw, H: fw}, sty.RGBA(0, 0, 0, 0.4), 8)
	p.ImageRegion(o.longBmp, ui.Rect{X: float32(x0), Y: float32(y0), W: float32(srcSide), H: float32(srcSide)},
		ui.Rect{X: fx, Y: fy, W: fw, H: fw})
	p.Border(ui.Rect{X: fx, Y: fy, W: fw, H: fw}, sty.RGBA(255, 255, 255, 0.95), 1.5, 8)
	midX, midY := fx+fw/2, fy+fw/2
	seam := sty.RGBA(255, 64, 64, 0.95)
	p.Fill(ui.Rect{X: fx, Y: midY, W: fw, H: 1}, seam, 0)
	p.Fill(ui.Rect{X: midX, Y: fy, W: 1, H: fw}, seam, 0)
	layout := p.ShapeText("2×", sty.Of(sty.FontSize(10), sty.TextColor(sty.RGB(255, 255, 255))), 30)
	p.Fill(ui.Rect{X: fx + 6, Y: fy + 4, W: layout.Width + 8, H: layout.Height + 2},
		sty.RGBA(0, 0, 0, 0.65), 3)
	p.Text(layout, fx+10, fy+5, sty.RGB(255, 255, 255))
}

func drawCropLine(p *ui.Painter, r ui.Rect, vertical bool) {
	p.Fill(r, sty.RGBA(255, 196, 64, 0.9), 0)
	for i := 0; i < 3; i++ {
		if vertical {
			p.Fill(ui.Rect{X: r.X - 0.5, Y: r.Y + r.H*float32(i)/3, W: 4, H: 10},
				sty.RGBA(255, 196, 64, 1), 2)
		} else {
			p.Fill(ui.Rect{X: r.X + r.W*float32(i)/3, Y: r.Y - 0.5, W: 10, H: 4},
				sty.RGBA(255, 196, 64, 1), 2)
		}
	}
}

func (o *overlay) longPointer(x, y float64, kind ui.PointerEventKind, clicks int) bool {
	l := o.long
	if l == nil {
		return false
	}
	winW, winH := o.win.Size()
	r := ui.Rect{W: float32(winW), H: float32(winH)}
	dst, scale := o.longLayout(r)
	_ = clicks
	l.pointer = ui.Point{X: float32(x), Y: float32(y)}
	if l.horizontal {
		x0 := dst.X + float32(l.cropTop)*scale
		x1 := dst.X + dst.W - float32(l.cropBottom)*scale
		switch kind {
		case ui.PointerPress:
			if math.Abs(x-float64(x0)) < 8 {
				o.longDrag = 1
			} else if math.Abs(x-float64(x1)) < 8 {
				o.longDrag = 2
			}
		case ui.PointerMove:
			if o.longDrag == 1 && scale > 0 {
				l.cropTop = max(0, min(o.longAxisLen()-l.cropBottom-1, int((float32(x)-dst.X)/scale)))
			} else if o.longDrag == 2 && scale > 0 {
				l.cropBottom = max(0, min(o.longAxisLen()-l.cropTop-1, int((dst.X+dst.W-float32(x))/scale)))
			}
		case ui.PointerRelease, ui.PointerCancel:
			o.longDrag = 0
		}
	} else {
		y0 := dst.Y + float32(l.cropTop)*scale
		y1 := dst.Y + dst.H - float32(l.cropBottom)*scale
		switch kind {
		case ui.PointerPress:
			if math.Abs(y-float64(y0)) < 8 {
				o.longDrag = 1
			} else if math.Abs(y-float64(y1)) < 8 {
				o.longDrag = 2
			}
		case ui.PointerMove:
			if o.longDrag == 1 && scale > 0 {
				l.cropTop = max(0, min(o.longAxisLen()-l.cropBottom-1, int((float32(y)-dst.Y)/scale)))
			} else if o.longDrag == 2 && scale > 0 {
				l.cropBottom = max(0, min(o.longAxisLen()-l.cropTop-1, int((dst.Y+dst.H-float32(y))/scale)))
			}
		case ui.PointerRelease, ui.PointerCancel:
			o.longDrag = 0
		}
	}
	o.canvas.Repaint()
	return true
}
