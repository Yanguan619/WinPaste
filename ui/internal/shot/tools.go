//go:build !noscreencapture

package shot

import (
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"

	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// toolKind is one annotation tool in the selection toolbar. The first batch
// is deliberately small: every tool here has a working preview and export.
type toolKind int

type dragMode int

const (
	dragNone dragMode = iota
	dragSelect
	dragMoveSel
	dragResize
	dragAnnot
	dragAnnotMove
	dragAnnotCurve
	dragAnnotLeader
)

const (
	toolMove toolKind = iota
	toolRect
	toolEllipse
	toolPolyline
	toolArrow
	toolPen
	toolHighlighter
	toolText
	toolNumber
	toolMosaic
	toolEraser
	toolSpotlight
	toolWatermark
	toolMagnifier
	toolAutoMosaic
)

type toolDef struct {
	kind  toolKind
	label string
	key   string
	icon  *ui.SVG
}

const toolSVGOpen = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">`
const toolSVGClose = `</svg>`

func toolSVG(body string) *ui.SVG {
	return ui.MustParseSVG([]byte(toolSVGOpen + body + toolSVGClose))
}

var (
	iconMove        = toolSVG(`<path d="M12 3v18"/><path d="M3 12h18"/><path d="m8 7 4-4 4 4"/><path d="m8 17 4 4 4-4"/><path d="m7 8-4 4 4 4"/><path d="m17 8 4 4-4 4"/>`)
	iconRect        = toolSVG(`<rect x="3.5" y="5" width="17" height="14" rx="1.5"/>`)
	iconEllipse     = toolSVG(`<path d="M12 5c4.7 0 8.5 3.1 8.5 7s-3.8 7-8.5 7-8.5-3.1-8.5-7 3.8-7 8.5-7z"/>`)
	iconArrow       = toolSVG(`<path d="M5 19 19 5"/><path d="M9 5h10v10"/>`)
	iconPen         = toolSVG(`<path d="M21.2 6.8a2.4 2.4 0 0 0-3.4-3.4L3 18.2V22h3.8z"/><path d="m15 5 4 4"/>`)
	iconHighlighter = toolSVG(`<path d="m9 11-6 6v4h9l3-3"/><path d="M22 12 17.4 7.4a2 2 0 0 0-2.8 0l-5.2 5.2a2 2 0 0 0 0 2.8l3.2 3.2a2 2 0 0 0 2.8 0z"/>`)
	iconText        = toolSVG(`<path d="M4 6V4h16v2"/><path d="M12 4v16"/><path d="M8 20h8"/>`)
	iconNumber      = toolSVG(`<circle cx="12" cy="12" r="9"/><path d="M12 7v10"/><path d="m9.5 9.5 2.5-2.5"/>`)
	iconMosaic      = toolSVG(`<rect x="4" y="4" width="6" height="6"/><rect x="14" y="4" width="6" height="6"/><rect x="4" y="14" width="6" height="6"/><rect x="14" y="14" width="6" height="6"/>`)
	iconPolyline    = toolSVG(`<path d="M4 18 9 8l5 9 6-12"/>`)
	iconEraser      = toolSVG(`<path d="m7 20 10-10a3 3 0 0 0-4-4L3 16v4z"/><path d="M13 20h8"/>`)
	iconSpotlight   = toolSVG(`<circle cx="12" cy="12" r="4"/><path d="M12 2v3"/><path d="M12 19v3"/><path d="M2 12h3"/><path d="M19 12h3"/><path d="m5 5 2 2"/><path d="m17 17 2 2"/><path d="m19 5-2 2"/><path d="m7 17-2 2"/>`)
	iconWatermark   = toolSVG(`<path d="M4 17 15 6a3 3 0 0 1 4 4L8 21H4z"/><path d="M13 8l3 3"/><path d="M4 4h7"/>`)
	iconMagnifier   = toolSVG(`<circle cx="10.5" cy="10.5" r="6.5"/><path d="m15.5 15.5 5 5"/><path d="M8 10.5h5"/><path d="M10.5 8v5"/>`)
	iconAutoMosaic  = toolSVG(`<rect x="3" y="3" width="8" height="8"/><rect x="13" y="3" width="8" height="8"/><rect x="3" y="13" width="8" height="8"/><rect x="13" y="13" width="8" height="8"/><path d="m17 17 3 3"/>`)
	iconCopy        = toolSVG(`<rect x="9" y="9" width="12" height="12" rx="2"/><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1"/>`)
	iconPinTool     = toolSVG(`<path d="M12 17v5"/><path d="M9 10.76a2 2 0 0 1-1.11 1.79l-1.78.9A2 2 0 0 0 5 15.24V16a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-.76a2 2 0 0 0-1.11-1.79l-1.78-.9A2 2 0 0 1 15 10.76V7a1 1 0 0 1 1-1 2 2 0 0 0 0-4H8a2 2 0 0 0 0 4 1 1 0 0 1 1 1z"/>`)
	iconRecord      = toolSVG(`<circle cx="12" cy="12" r="9"/><circle cx="12" cy="12" r="3" fill="currentColor"/>`)
	iconClose       = toolSVG(`<path d="M18 6 6 18"/><path d="m6 6 12 12"/>`)
)

var toolDefs = []toolDef{
	{toolMove, "移动选区", "", iconMove},
	{toolRect, "矩形", "Shift+1", iconRect},
	{toolEllipse, "椭圆", "", iconEllipse},
	{toolPolyline, "折线", "Shift+2", iconPolyline},
	{toolArrow, "箭头", "Shift+3", iconArrow},
	{toolNumber, "序号", "Shift+4", iconNumber},
	{toolPen, "画笔", "Shift+5", iconPen},
	{toolHighlighter, "记号笔", "Shift+6", iconHighlighter},
	{toolMosaic, "马赛克", "Shift+7", iconMosaic},
	{toolText, "文字", "Shift+8", iconText},
	{toolEraser, "橡皮擦", "Shift+9", iconEraser},
	{toolSpotlight, "聚光灯", "Shift+0", iconSpotlight},
	{toolWatermark, "水印", "Shift+-", iconWatermark},
	{toolMagnifier, "放大镜", "Shift+=", iconMagnifier},
	{toolAutoMosaic, "自动马赛克", "Shift+[", iconAutoMosaic},
}

var toolSlugs = map[toolKind]string{
	toolMove: "move", toolRect: "rect", toolEllipse: "ellipse",
	toolPolyline: "polyline", toolArrow: "arrow", toolNumber: "number",
	toolPen: "pen", toolHighlighter: "highlighter", toolMosaic: "mosaic",
	toolText: "text", toolEraser: "eraser", toolSpotlight: "spotlight",
	toolWatermark: "watermark", toolMagnifier: "magnifier", toolAutoMosaic: "automosaic",
}

func toolSlug(k toolKind) string {
	if s, ok := toolSlugs[k]; ok {
		return s
	}
	return "rect"
}

// defaultToolOrder keeps PixPin's grouping: shapes, arrows/ink, text/badges,
// privacy, then special marks.
func defaultToolOrder() []toolKind {
	return []toolKind{
		toolRect, toolEllipse, toolPolyline,
		toolArrow, toolPen, toolHighlighter,
		toolText, toolNumber,
		toolMosaic, toolEraser, toolAutoMosaic,
		toolSpotlight, toolWatermark, toolMagnifier,
	}
}

func parseToolOrder(value string) []toolKind {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	bySlug := map[string]toolKind{}
	for k, s := range toolSlugs {
		bySlug[s] = k
	}
	seen := map[toolKind]bool{}
	var out []toolKind
	for _, part := range strings.Split(value, ",") {
		slug := strings.ToLower(strings.TrimSpace(part))
		if k, ok := bySlug[slug]; ok && !seen[k] && k != toolMove {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func toolOrderString(order []toolKind) string {
	parts := make([]string, len(order))
	for i, k := range order {
		parts[i] = toolSlug(k)
	}
	return strings.Join(parts, ",")
}

func (o *overlay) moveActiveTool(step int) {
	kind := o.curTool()
	if kind == toolMove {
		return
	}
	at := -1
	for i, k := range o.toolOrder {
		if k == kind {
			at = i
		}
	}
	if at < 0 {
		return
	}
	to := max(0, min(at+step, len(o.toolOrder)-1))
	if to == at {
		return
	}
	next := append([]toolKind(nil), o.toolOrder...)
	next = append(next[:at], next[at+1:]...)
	next = append(next[:to], append([]toolKind{kind}, next[to:]...)...)
	o.toolOrder = next
	o.persistToolSettings()
	o.toast("已移动工具，下次截图生效")
}

func toolDefOf(kind toolKind) toolDef {
	for _, d := range toolDefs {
		if d.kind == kind {
			return d
		}
	}
	return toolDefs[1]
}

// annotation is one mark on the selection. Coordinates are DIPs relative to
// the overlay window, so moving the selection can translate it as a whole.
type annotation struct {
	kind    toolKind
	a, b    ui.Point
	points  []ui.Point
	text    string
	number  int
	style   int
	size    float64
	stroke  float64
	curve   float64
	label   string
	bold    bool
	italic  bool
	outline bool
	family  string
	wrap    float64
	ink     color.RGBA
	bg      color.RGBA
	opacity float64
}

// cloneAnnotations copies annotations and their point slices, keeping undo
// snapshots independent from the live marks.
func cloneAnnotations(in []annotation) []annotation {
	if len(in) == 0 {
		return nil
	}
	out := make([]annotation, len(in))
	for i, a := range in {
		out[i] = a
		if len(a.points) > 0 {
			out[i].points = append([]ui.Point(nil), a.points...)
		}
	}
	return out
}

func translateAnnotations(in []annotation, dx, dy float32) []annotation {
	out := make([]annotation, len(in))
	for i, a := range in {
		out[i] = a
		out[i].a = ui.Point{X: a.a.X + dx, Y: a.a.Y + dy}
		out[i].b = ui.Point{X: a.b.X + dx, Y: a.b.Y + dy}
		if len(a.points) > 0 {
			pts := make([]ui.Point, len(a.points))
			for j, p := range a.points {
				pts[j] = ui.Point{X: p.X + dx, Y: p.Y + dy}
			}
			out[i].points = pts
		}
	}
	return out
}

func cloneHistory(in [][]annotation) [][]annotation {
	if len(in) == 0 {
		return nil
	}
	out := make([][]annotation, len(in))
	for i, snap := range in {
		out[i] = cloneAnnotations(snap)
	}
	return out
}

func translateHistory(in [][]annotation, dx, dy float32) [][]annotation {
	if len(in) == 0 {
		return nil
	}
	out := make([][]annotation, len(in))
	for i, snap := range in {
		out[i] = translateAnnotations(snap, dx, dy)
	}
	return out
}

func annotationRect(a annotation) rectF {
	return normalize(float64(a.a.X), float64(a.a.Y), float64(a.b.X), float64(a.b.Y))
}

func pointInRect(r rectF, x, y float32) bool {
	return float64(x) >= r.X && float64(x) <= r.X+r.W && float64(y) >= r.Y && float64(y) <= r.Y+r.H
}

func annotationBounds(a annotation) rectF {
	switch a.kind {
	case toolRect, toolEllipse, toolMosaic, toolSpotlight, toolWatermark:
		return annotationRect(a)
	case toolArrow:
		b := normalize(float64(a.a.X), float64(a.a.Y), float64(a.b.X), float64(a.b.Y))
		if a.curve != 0 {
			c, _ := arrowControl(a)
			b = unionRect(b, rectF{X: float64(c.X), Y: float64(c.Y), W: 1, H: 1})
		}
		return b
	case toolPen, toolHighlighter, toolPolyline:
		return pathBounds(a.points)
	case toolText:
		if a.text == "" {
			return rectF{X: float64(a.a.X), Y: float64(a.a.Y), W: 1, H: 1}
		}
		lines := 1
		for _, r := range a.text {
			if r == '\n' {
				lines++
			}
		}
		return rectF{X: float64(a.a.X) - 3, Y: float64(a.a.Y) - 3,
			W: 8*float64(len([]rune(a.text))) + 6, H: 24*float64(lines) + 6}
	case toolNumber:
		r := numberRadiusOf(a)
		return rectF{X: float64(a.a.X) - r, Y: float64(a.a.Y) - r,
			W: r * 2, H: r * 2}
	case toolMagnifier:
		b := annotationRect(a)
		src := rectF{X: float64(a.a.X) - 20, Y: float64(a.a.Y) - 20, W: 40, H: 40}
		return unionRect(b, src)
	}
	return annotationRect(a)
}

func annotationTouches(a annotation, r rectF) bool {
	b := annotationBounds(a)
	return b.X < r.X+r.W && b.X+b.W > r.X && b.Y < r.Y+r.H && b.Y+b.H > r.Y
}

// hitAnnotationIndex returns the topmost annotation under pt, with a little
// slack so thin lines are easy to grab.
func hitAnnotationIndex(annots []annotation, pt ui.Point) int {
	for i := len(annots) - 1; i >= 0; i-- {
		r := annotationBounds(annots[i])
		r.X -= 4
		r.Y -= 4
		r.W += 8
		r.H += 8
		if pointInRect(r, pt.X, pt.Y) {
			return i
		}
	}
	return -1
}

// renumber makes visible sequence badges 1..n after a deletion. Manually
// typed numbers keep their relative order but still close the gaps.
func renumber(annots []annotation) int {
	n := 0
	for i := range annots {
		if annots[i].kind == toolNumber {
			n++
			annots[i].number = n
		}
	}
	return n + 1
}

// annotationInk is the default mark color: the red used by the reference
// toolbar's live example.
var annotationInk = sty.RGB(229, 72, 77)

const (
	markWidth        = 3.0
	highlighterWidth = 14.0
	mosaicBlock      = 8.0
	numberRadius     = 11.0
	textFontSize     = 18.0
)

func rectPath(r rectF) *ui.Path {
	p := new(ui.Path)
	p.MoveTo(float32(r.X), float32(r.Y)).
		LineTo(float32(r.X+r.W), float32(r.Y)).
		LineTo(float32(r.X+r.W), float32(r.Y+r.H)).
		LineTo(float32(r.X), float32(r.Y+r.H)).
		Close()
	return p
}

func ellipsePath(r rectF) *ui.Path {
	p := new(ui.Path)
	addEllipseTo(p, r)
	return p
}

func addEllipseTo(p *ui.Path, r rectF) {
	cx := float32(r.X + r.W/2)
	cy := float32(r.Y + r.H/2)
	rx := float32(r.W / 2)
	ry := float32(r.H / 2)
	const k = 0.5522847498
	p.MoveTo(cx+rx, cy)
	p.CubeTo(cx+rx, cy+ry*k, cx+rx*k, cy+ry, cx, cy+ry)
	p.CubeTo(cx-rx*k, cy+ry, cx-rx, cy+ry*k, cx-rx, cy)
	p.CubeTo(cx-rx, cy-ry*k, cx-rx*k, cy-ry, cx, cy-ry)
	p.CubeTo(cx+rx*k, cy-ry, cx+rx, cy-ry*k, cx+rx, cy)
	p.Close()
}

func addRectTo(p *ui.Path, r rectF) {
	p.MoveTo(float32(r.X), float32(r.Y)).
		LineTo(float32(r.X+r.W), float32(r.Y)).
		LineTo(float32(r.X+r.W), float32(r.Y+r.H)).
		LineTo(float32(r.X), float32(r.Y+r.H)).
		Close()
}

func polyPoints(points []ui.Point) [][2]float32 {
	out := make([][2]float32, len(points))
	for i, p := range points {
		out[i] = [2]float32{p.X, p.Y}
	}
	return out
}

// arrowHead returns the three points of the solid arrow head at b.
func arrowHead(a, b ui.Point) (ui.Point, ui.Point, ui.Point) {
	dx := float64(b.X - a.X)
	dy := float64(b.Y - a.Y)
	length := math.Hypot(dx, dy)
	if length < 1 {
		return b, b, b
	}
	ux, uy := dx/length, dy/length
	head := math.Min(18, length*0.45)
	half := head * 0.52
	tip := ui.Point{X: b.X, Y: b.Y}
	baseX := float64(b.X) - ux*head
	baseY := float64(b.Y) - uy*head
	left := ui.Point{X: float32(baseX - uy*half), Y: float32(baseY + ux*half)}
	right := ui.Point{X: float32(baseX + uy*half), Y: float32(baseY - ux*half)}
	return tip, left, right
}

func fillTriangle(p *ui.Painter, a, b, c ui.Point, col sty.Color) {
	path := new(ui.Path)
	path.MoveTo(a.X, a.Y).LineTo(b.X, b.Y).LineTo(c.X, c.Y).Close()
	p.FillPath(path, col)
}

func (o *overlay) drawAnnotation(p *ui.Painter, a *annotation) {
	width := float32(o.strokeOf(*a))
	switch a.kind {
	case toolRect:
		r := annotationRect(*a)
		if r.W < 1 || r.H < 1 {
			return
		}
		p.Border(ui.Rect{X: float32(r.X), Y: float32(r.Y), W: float32(r.W), H: float32(r.H)},
			o.inkOf(*a), width, 0)
	case toolEllipse:
		r := annotationRect(*a)
		if r.W < 1 || r.H < 1 {
			return
		}
		p.StrokePath(ellipsePath(r), width, o.inkOf(*a))
	case toolArrow:
		o.drawArrow(p, *a, width)
	case toolPen:
		if len(a.points) >= 2 {
			p.StrokePolyline(polyPoints(a.points), width, o.inkOf(*a))
		}
	case toolHighlighter:
		if len(a.points) >= 2 {
			p.StrokePolyline(polyPoints(a.points), highlighterWidth, sty.RGBA(255, 214, 10, 0.32))
		}
	case toolText:
		o.drawTextMark(p, *a)
	case toolNumber:
		o.drawNumber(p, a)
	case toolMosaic:
		o.drawMosaic(p, *a)
	case toolPolyline:
		if len(a.points) >= 2 {
			p.StrokePolyline(polyPoints(a.points), width, o.inkOf(*a))
		}
	case toolEraser:
		r := annotationRect(*a)
		if r.W < 1 || r.H < 1 {
			return
		}
		dash := rectPath(r).Dash(0, 5, 4)
		p.StrokePath(dash, 1.2, sty.RGBA(255, 255, 255, 0.85))
	case toolSpotlight:
		r := annotationRect(*a)
		if r.W < 1 || r.H < 1 || o.sel.empty() {
			return
		}
		path := new(ui.Path)
		addRectTo(path, o.sel)
		if a.style == 1 {
			addEllipseTo(path, r)
		} else {
			addRectTo(path, r)
		}
		path.FillRule(ui.EvenOdd)
		alpha := a.opacity
		if alpha <= 0 {
			alpha = o.spotAlpha
		}
		if alpha <= 0 {
			alpha = 0.62
		}
		p.FillPath(path, sty.RGBA(0, 0, 0, float32(alpha)))
	case toolWatermark:
		o.drawWatermark(p, *a)
	case toolMagnifier:
		o.drawZoomMark(p, *a)
	case toolAutoMosaic:
		// Expands into mosaic annotations when OCR returns; nothing to draw.
	}
}

func (o *overlay) markWidth() float32 {
	if o.stroke > 0 {
		return float32(o.stroke)
	}
	return markWidth
}

func (o *overlay) strokeOf(a annotation) float64 {
	if a.stroke > 0 {
		return a.stroke
	}
	return float64(o.markWidth())
}

func annotationStroke(a annotation) float64 {
	if a.stroke > 0 {
		return a.stroke
	}
	return markWidth
}

func numberRadiusOf(a annotation) float64 {
	if a.stroke > 0 {
		return 8 + a.stroke
	}
	return numberRadius
}

// drawAnnotationHandles shows the arrow curve control for the selected mark.
func (o *overlay) drawAnnotationHandles(p *ui.Painter) {
	if o.selAnnot < 0 || o.selAnnot >= len(o.annots) {
		return
	}
	a := o.annots[o.selAnnot]
	if a.kind != toolArrow {
		return
	}
	ctrl, mid := arrowControl(a)
	dash := new(ui.Path)
	dash.MoveTo(a.a.X, a.a.Y).LineTo(ctrl.X, ctrl.Y).LineTo(a.b.X, a.b.Y)
	p.StrokePath(dash.Dash(0, 4, 3), 1, sty.RGBA(255, 255, 255, 0.55))
	p.Fill(ui.Rect{X: ctrl.X - 4, Y: ctrl.Y - 4, W: 8, H: 8},
		sty.RGB(255, 255, 255), 4)
	p.Border(ui.Rect{X: ctrl.X - 4, Y: ctrl.Y - 4, W: 8, H: 8},
		overlayAccent, 1, 1)
	_ = mid
}

// arrowControl returns the quadratic control point and the curve midpoint.
func arrowControl(a annotation) (ui.Point, ui.Point) {
	ax, ay := float64(a.a.X), float64(a.a.Y)
	bx, by := float64(a.b.X), float64(a.b.Y)
	dx, dy := bx-ax, by-ay
	length := math.Hypot(dx, dy)
	if length < 1 {
		return a.a, a.a
	}
	ux, uy := dx/length, dy/length
	nx, ny := -uy, ux
	mx, my := (ax+bx)/2, (ay+by)/2
	off := a.curve * length * 0.4
	ctrl := ui.Point{X: float32(mx + nx*off), Y: float32(my + ny*off)}
	mid := ui.Point{X: float32(mx + nx*off*0.5), Y: float32(my + ny*off*0.5)}
	return ctrl, mid
}

// snapAngle keeps a line at 15-degree increments while Shift is held.
func snapAngle(a, b ui.Point) ui.Point {
	dx := float64(b.X - a.X)
	dy := float64(b.Y - a.Y)
	l := math.Hypot(dx, dy)
	if l < 1 {
		return b
	}
	angle := math.Atan2(dy, dx)
	step := math.Pi / 12
	angle = math.Round(angle/step) * step
	return ui.Point{X: a.X + float32(math.Cos(angle)*l), Y: a.Y + float32(math.Sin(angle)*l)}
}

// arrowPoints samples the quadratic curve so preview and export share the
// same geometry.
func arrowPoints(a annotation) []ui.Point {
	if a.curve == 0 {
		return []ui.Point{a.a, a.b}
	}
	c, _ := arrowControl(a)
	const steps = 28
	out := make([]ui.Point, steps+1)
	for i := 0; i <= steps; i++ {
		t := float64(i) / steps
		u := 1 - t
		out[i] = ui.Point{
			X: float32(u*u*float64(a.a.X) + 2*u*t*float64(c.X) + t*t*float64(a.b.X)),
			Y: float32(u*u*float64(a.a.Y) + 2*u*t*float64(c.Y) + t*t*float64(a.b.Y)),
		}
	}
	return out
}

func drawArrowHead(p *ui.Painter, from, to ui.Point, width float32, style int, col sty.Color) {
	dx := float64(to.X - from.X)
	dy := float64(to.Y - from.Y)
	length := math.Hypot(dx, dy)
	if length < 1 {
		return
	}
	ux, uy := dx/length, dy/length
	head := math.Min(18, length*0.6)
	half := head * 0.5
	bx, by := float64(to.X)-ux*head, float64(to.Y)-uy*head
	left := ui.Point{X: float32(bx - uy*half), Y: float32(by + ux*half)}
	right := ui.Point{X: float32(bx + uy*half), Y: float32(by - ux*half)}
	if style == 1 {
		p.StrokePolyline([][2]float32{{to.X, to.Y}, {left.X, left.Y}}, width, col)
		p.StrokePolyline([][2]float32{{to.X, to.Y}, {right.X, right.Y}}, width, col)
		return
	}
	fillTriangle(p, to, left, right, col)
}

func (o *overlay) drawArrow(p *ui.Painter, a annotation, width float32) {
	pts := arrowPoints(a)
	if len(pts) < 2 {
		return
	}
	col := o.inkOf(a)
	poly := polyPoints(pts)
	switch a.style {
	case 4:
		path := new(ui.Path)
		path.MoveTo(poly[0][0], poly[0][1])
		for _, pt := range poly[1:] {
			path.LineTo(pt[0], pt[1])
		}
		p.StrokePath(path.Dash(0, 6, 4), width, col)
	default:
		p.StrokePolyline(poly, width, col)
	}
	end := len(pts) - 1
	drawArrowHead(p, pts[max(0, end-2)], pts[end], width, a.style, col)
	if a.style == 2 {
		drawArrowHead(p, pts[min(2, end)], pts[0], width, 0, col)
	}
	if a.style == 3 {
		// Dimension line: perpendicular ticks at both ends and the length.
		dx := float64(pts[end].X - pts[0].X)
		dy := float64(pts[end].Y - pts[0].Y)
		l := math.Hypot(dx, dy)
		if l > 1 {
			ux, uy := dx/l, dy/l
			nx, ny := -uy*7, ux*7
			p.StrokePolyline([][2]float32{
				{float32(float64(pts[0].X) - nx), float32(float64(pts[0].Y) - ny)},
				{float32(float64(pts[0].X) + nx), float32(float64(pts[0].Y) + ny)},
			}, 1.5, col)
			p.StrokePolyline([][2]float32{
				{float32(float64(pts[end].X) - nx), float32(float64(pts[end].Y) - ny)},
				{float32(float64(pts[end].X) + nx), float32(float64(pts[end].Y) + ny)},
			}, 1.5, col)
		}
		label := itoa(int(math.Round(l))) + " px"
		layout := p.ShapeText(label, sty.Of(sty.FontSize(11), sty.TextColor(col)), 120)
		mid := pts[len(pts)/2]
		p.Text(layout, mid.X-layout.Width/2, mid.Y-layout.Height-4, col)
	}
	if a.label != "" {
		layout := p.ShapeText(a.label,
			sty.Of(sty.FontSize(11), sty.TextColor(sty.RGB(255, 255, 255))), 180)
		at := pts[len(pts)/2]
		box := ui.Rect{X: at.X - layout.Width/2 - 5, Y: at.Y - layout.Height - 10,
			W: layout.Width + 10, H: layout.Height + 6}
		p.Fill(box, sty.RGBA(20, 22, 26, 0.82), 4)
		p.Text(layout, at.X-layout.Width/2, at.Y-layout.Height-7, sty.RGB(255, 255, 255))
	}
}

func (o *overlay) textAttrs(a annotation) sty.Attr {
	size := a.size
	if size <= 0 {
		size = textFontSize
	}
	attrs := []sty.Attr{sty.FontSize(float32(size)), sty.TextColor(o.inkOf(a))}
	if family := textFamilyOf(a.family); family != "" {
		attrs = append(attrs, sty.Font(family))
	}
	if a.bold {
		attrs = append(attrs, sty.FontWeight(700))
	}
	if a.italic {
		attrs = append(attrs, sty.Italic(true))
	}
	if a.outline {
		attrs = append(attrs, ui.TextStroke(1.5, sty.RGBA(255, 255, 255, 0.92)))
	}
	return sty.Of(attrs...)
}

func annotationInkOf(a annotation) color.RGBA {
	if a.ink.A == 0 && a.ink.R == 0 && a.ink.G == 0 && a.ink.B == 0 {
		return color.RGBA{229, 72, 77, 255}
	}
	return a.ink
}

func (o *overlay) inkOf(a annotation) sty.Color {
	c := annotationInkOf(a)
	return sty.RGBA(c.R, c.G, c.B, float32(c.A)/255)
}

// textWrapDIP is the width annotation text wraps at, in DIP. Preview and
// export share it so a copied or pinned image keeps the same line breaks.
func textWrapDIP(selW float64) float64 {
	if selW <= 0 {
		return 520
	}
	return min(max(80, selW-12), 720)
}

const defaultTextFamily = "Microsoft YaHei UI"

var textFamilies = []string{
	defaultTextFamily,
	"SimSun",
	"SimHei",
	"Segoe UI",
	"Consolas",
}

func textFamilyOf(family string) string {
	if family == "" {
		return defaultTextFamily
	}
	return family
}

// cycleTextFamily switches the text font and applies it to a selected mark.
func (o *overlay) cycleTextFamily() {
	idx := 0
	for i, f := range textFamilies {
		if f == o.textFamily {
			idx = i
			break
		}
	}
	o.textFamily = textFamilies[(idx+1)%len(textFamilies)]
	if o.selAnnot >= 0 && o.selAnnot < len(o.annots) && o.annots[o.selAnnot].kind == toolText {
		o.pushUndo()
		o.annots[o.selAnnot].family = o.textFamily
		o.canvas.Repaint()
	}
	names := map[string]string{
		"Microsoft YaHei UI": "微软雅黑",
		"SimSun":             "宋体",
		"SimHei":             "黑体",
		"Segoe UI":           "Segoe UI",
		"Consolas":           "Consolas",
	}
	o.toast("字体：" + names[o.textFamily])
}

var waterColors = []struct {
	c    color.RGBA
	name string
}{
	{color.RGBA{255, 255, 255, 255}, "白色"},
	{color.RGBA{210, 210, 210, 255}, "浅灰"},
	{color.RGBA{229, 72, 77, 255}, "红色"},
	{color.RGBA{0, 150, 255, 255}, "蓝色"},
	{color.RGBA{28, 30, 34, 255}, "黑色"},
}

var markColors = []struct {
	c    color.RGBA
	name string
}{
	{color.RGBA{229, 72, 77, 255}, "红色"},
	{color.RGBA{255, 196, 0, 255}, "黄色"},
	{color.RGBA{46, 204, 113, 255}, "绿色"},
	{color.RGBA{0, 150, 255, 255}, "蓝色"},
	{color.RGBA{255, 255, 255, 255}, "白色"},
	{color.RGBA{24, 26, 30, 255}, "黑色"},
}

// cycleMarkColor switches the ink used by new shapes and recolours a selected
// mark in place, so an existing annotation can be edited without redrawing it.
func (o *overlay) cycleMarkColor() {
	idx := 0
	for i, m := range markColors {
		if m.c == o.markInk {
			idx = i
			break
		}
	}
	next := markColors[(idx+1)%len(markColors)]
	o.markInk = next.c
	if o.selAnnot >= 0 && o.selAnnot < len(o.annots) && o.annots[o.selAnnot].kind != toolWatermark {
		o.pushUndo()
		o.annots[o.selAnnot].ink = next.c
	}
	o.toast("标注颜色：" + next.name)
}

func (o *overlay) selectedWatermark() *annotation {
	if o.selAnnot >= 0 && o.selAnnot < len(o.annots) && o.annots[o.selAnnot].kind == toolWatermark {
		return &o.annots[o.selAnnot]
	}
	return nil
}

func (o *overlay) selectedSpotlight() *annotation {
	if o.selAnnot >= 0 && o.selAnnot < len(o.annots) && o.annots[o.selAnnot].kind == toolSpotlight {
		return &o.annots[o.selAnnot]
	}
	return nil
}

func (o *overlay) adjustSpotAlpha(delta float64) {
	o.spotAlpha = clampFloat(o.spotAlpha+delta, 0.1, 0.95)
	if a := o.selectedSpotlight(); a != nil {
		o.pushUndo()
		a.opacity = o.spotAlpha
	}
	o.toast("聚光灯暗度 " + strconv.Itoa(int(o.spotAlpha*100)) + "%")
}

func (o *overlay) adjustZoomFactor(delta float64) {
	o.zoomFactor = clampFloat(o.zoomFactor+delta, 1.2, 6)
	if o.selAnnot >= 0 && o.selAnnot < len(o.annots) && o.annots[o.selAnnot].kind == toolMagnifier {
		o.pushUndo()
		o.annots[o.selAnnot].size = o.zoomFactor
	}
	o.toast("放大倍数 " + strconv.FormatFloat(o.zoomFactor, 'f', 1, 64) + "x")
}

func (o *overlay) cycleWaterColor() {
	idx := 0
	for i, w := range waterColors {
		if w.c == o.waterColor {
			idx = i
			break
		}
	}
	next := waterColors[(idx+1)%len(waterColors)]
	o.waterColor = next.c
	if a := o.selectedWatermark(); a != nil {
		o.pushUndo()
		a.ink = next.c
	}
	o.toast("水印颜色：" + next.name)
}

func (o *overlay) adjustWaterSize(delta float64) {
	o.waterSize = clampFloat(o.waterSize+delta, 10, 96)
	if a := o.selectedWatermark(); a != nil {
		o.pushUndo()
		a.size = o.waterSize
	}
	o.toast("水印字号 " + strconv.Itoa(int(o.waterSize)))
}

func (o *overlay) adjustWaterAlpha(delta float64) {
	o.waterAlpha = clampFloat(o.waterAlpha+delta, 0.1, 1)
	if a := o.selectedWatermark(); a != nil {
		o.pushUndo()
		a.opacity = o.waterAlpha
	}
	o.toast("水印透明度 " + strconv.Itoa(int(o.waterAlpha*100)) + "%")
}

func (o *overlay) drawTextMark(p *ui.Painter, a annotation) {
	if a.text == "" {
		return
	}
	wrap := a.wrap
	if wrap <= 0 {
		wrap = textWrapDIP(o.sel.W)
	}
	layout := p.ShapeText(a.text, o.textAttrs(a), float32(wrap))
	if a.bg.A != 0 {
		p.Fill(ui.Rect{X: a.a.X - 4, Y: a.a.Y - 3,
			W: layout.Width + 8, H: layout.Height + 6},
			sty.RGBA(a.bg.R, a.bg.G, a.bg.B, float32(a.bg.A)/255), 3)
	}
	p.Text(layout, a.a.X, a.a.Y, o.inkOf(a))
}

func (o *overlay) drawWatermark(p *ui.Painter, a annotation) {
	text := a.text
	if text == "" {
		text = time.Now().Format("2006-01-02 15:04")
	}
	size := a.size
	if size <= 0 {
		size = o.waterSize
	}
	if size <= 0 {
		size = 22
	}
	alpha := a.opacity
	if alpha <= 0 {
		alpha = o.waterAlpha
	}
	if alpha <= 0 {
		alpha = 0.62
	}
	ink := a.ink
	if ink.A == 0 && ink.R == 0 && ink.G == 0 && ink.B == 0 {
		ink = color.RGBA{255, 255, 255, 255}
	}
	col := sty.RGBA(ink.R, ink.G, ink.B, float32(alpha))
	attrs := sty.Of(sty.FontSize(float32(size)), sty.TextColor(col))
	layout := p.ShapeText(text, attrs, 420)
	sx, sy := float32(o.sel.X), float32(o.sel.Y)
	sw, sh := float32(o.sel.W), float32(o.sel.H)
	if a.style == 9 {
		stepX := layout.Width + 56
		stepY := layout.Height + 44
		for y := sy + 18; y < sy+sh-layout.Height; y += stepY {
			for x := sx + 18; x < sx+sw-layout.Width; x += stepX {
				p.Text(layout, x, y, col)
			}
		}
		return
	}
	pos := a.style
	if pos < 0 || pos > 8 {
		pos = 8
	}
	margin := float32(14)
	colIdx := pos % 3
	rowIdx := pos / 3
	x := sx + margin
	if colIdx == 1 {
		x = sx + (sw-layout.Width)/2
	} else if colIdx == 2 {
		x = sx + sw - layout.Width - margin
	}
	y := sy + margin
	if rowIdx == 1 {
		y = sy + (sh-layout.Height)/2
	} else if rowIdx == 2 {
		y = sy + sh - layout.Height - margin
	}
	p.Text(layout, x, y, col)
}

func onOff(v bool) string {
	if v {
		return "开"
	}
	return "关"
}

func (o *overlay) cycleTextBackground() {
	colors := []color.RGBA{
		{},
		{255, 246, 176, 190},
		{24, 26, 30, 190},
		{255, 255, 255, 210},
	}
	cur := 0
	for i, c := range colors {
		if c == o.textBG {
			cur = i
		}
	}
	next := (cur + 1) % len(colors)
	o.textBG = colors[next]
	name := []string{"无背景", "黄色", "深色", "白色"}[next]
	o.toast("文字背景：" + name)
}

// cycleToolStyle changes the active tool's style: arrow line style, watermark
// position, magnifier shape or text background.
func (o *overlay) cycleToolStyle() {
	switch o.curTool() {
	case toolArrow:
		o.arrowStyle = (o.arrowStyle + 1) % 5
		names := []string{"实心箭头", "线条箭头", "双向箭头", "尺寸线", "虚线箭头"}
		if o.selAnnot >= 0 && o.selAnnot < len(o.annots) && o.annots[o.selAnnot].kind == toolArrow {
			o.pushUndo()
			o.annots[o.selAnnot].style = o.arrowStyle
		}
		o.toast(names[o.arrowStyle])
	case toolWatermark:
		o.waterStyle = (o.waterStyle + 1) % 10
		if o.waterStyle == 9 {
			o.toast("水印：平铺")
		} else {
			names := []string{"左上", "上中", "右上", "左中", "居中", "右中", "左下", "下中", "右下"}
			o.toast("水印位置：" + names[o.waterStyle])
		}
	case toolMagnifier:
		o.zoomStyle = (o.zoomStyle + 1) % 6
		if o.selAnnot >= 0 && o.selAnnot < len(o.annots) && o.annots[o.selAnnot].kind == toolMagnifier {
			o.pushUndo()
			o.annots[o.selAnnot].style = o.zoomStyle
		}
		name := []string{"矩形", "椭圆", "矩形虚线", "椭圆虚线", "矩形虚线阴影", "椭圆虚线阴影"}[o.zoomStyle]
		o.toast("放大镜：" + name)
	case toolSpotlight:
		o.spotStyle = 1 - o.spotStyle
		if o.selAnnot >= 0 && o.selAnnot < len(o.annots) && o.annots[o.selAnnot].kind == toolSpotlight {
			o.pushUndo()
			o.annots[o.selAnnot].style = o.spotStyle
		}
		if o.spotStyle == 1 {
			o.toast("聚光灯：椭圆")
		} else {
			o.toast("聚光灯：矩形")
		}
	case toolText:
		o.cycleTextBackground()
	default:
		o.toast("当前工具没有可切换样式")
	}
	o.canvas.Repaint()
}

// drawZoomMark draws a magnifier annotation: the frame sits at b and shows
// the pixels around a at 2.4x, with a leader line back to the source.
func (o *overlay) drawZoomMark(p *ui.Painter, a annotation) {
	if o.bmp == nil {
		return
	}
	const frame = 132.0
	zoom := a.size
	if zoom <= 0 {
		zoom = 2.4
	}
	zoom = clampFloat(zoom, 1.2, 6)
	frameRect := rectF{X: float64(a.b.X), Y: float64(a.b.Y), W: frame, H: frame}
	if frameRect.X+frame > float64(o.dipW) {
		frameRect.X = float64(o.dipW) - frame - 4
	}
	if frameRect.Y+frame > float64(o.dipH) {
		frameRect.Y = float64(o.dipH) - frame - 4
	}
	sx, sy := o.scaleX(), o.scaleY()
	bw, bh := o.bmp.Size()
	side := frame / zoom
	cx := int(float64(a.a.X) * sx)
	cy := int(float64(a.a.Y) * sy)
	half := int(side * math.Max(sx, sy) / 2)
	x0 := max(0, min(cx-half, bw-1))
	y0 := max(0, min(cy-half, bh-1))
	x1 := min(bw, x0+int(side*sx))
	y1 := min(bh, y0+int(side*sy))
	leader := new(ui.Path)
	leader.MoveTo(a.a.X, a.a.Y).
		LineTo(float32(frameRect.X), float32(frameRect.Y))
	if a.style&2 != 0 {
		p.StrokePath(leader.Dash(0, 5, 4), 1.5, sty.RGBA(255, 255, 255, 0.75))
	} else {
		p.StrokePath(leader, 1.5, sty.RGBA(255, 255, 255, 0.75))
	}
	dst := ui.Rect{X: float32(frameRect.X), Y: float32(frameRect.Y), W: frame, H: frame}
	src := ui.Rect{X: float32(x0), Y: float32(y0), W: float32(x1 - x0), H: float32(y1 - y0)}
	if a.style&4 != 0 {
		p.Fill(ui.Rect{X: dst.X + 6, Y: dst.Y + 6, W: dst.W, H: dst.H},
			sty.RGBA(0, 0, 0, 0.38), 8)
	}
	if a.style&1 != 0 {
		clip := ellipsePath(frameRect)
		p.ClipPath(clip, func() {
			p.ImageRegion(o.bmp, src, dst)
		})
		p.StrokePath(clip, 2, sty.RGBA(255, 255, 255, 0.9))
	} else {
		p.ImageRegion(o.bmp, src, dst)
		p.Border(dst, sty.RGBA(255, 255, 255, 0.9), 2, 0)
	}
	p.Fill(ui.Rect{X: a.a.X - 4, Y: a.a.Y - 4, W: 8, H: 8},
		sty.RGBA(255, 255, 255, 0.85), 4)
}

func (o *overlay) drawNumber(p *ui.Painter, a *annotation) {
	cx, cy := a.a.X, a.a.Y
	if len(a.points) >= 2 {
		path := new(ui.Path)
		path.MoveTo(a.a.X, a.a.Y).LineTo(a.points[1].X, a.points[1].Y)
		p.StrokePath(path.Dash(0, 5, 4), 1.4, sty.RGBA(255, 255, 255, 0.85))
		if a.label != "" {
			layout := p.ShapeText(a.label,
				sty.Of(sty.FontSize(12), sty.TextColor(sty.RGB(255, 255, 255))), 220)
			box := ui.Rect{X: a.points[1].X + 6, Y: a.points[1].Y - layout.Height/2 - 3,
				W: layout.Width + 8, H: layout.Height + 6}
			p.Fill(box, sty.RGBA(20, 22, 26, 0.8), 3)
			p.Text(layout, a.points[1].X+10, a.points[1].Y-layout.Height/2, sty.RGB(255, 255, 255))
		}
	}
	r := float32(numberRadiusOf(*a))
	p.Fill(ui.Rect{X: cx - r, Y: cy - r, W: r * 2, H: r * 2}, o.inkOf(*a), r)
	label := strconv.Itoa(a.number)
	layout := p.ShapeText(label, sty.Of(sty.FontSize(13), sty.TextColor(sty.RGB(255, 255, 255))), 30)
	p.Text(layout, cx-layout.Width/2, cy-layout.Height/2, sty.RGB(255, 255, 255))
}

// drawMosaic samples the captured image and paints blocks over it. Preview
// and export share mosaicBlock, so the mark keeps its scale at any DPI.
func (o *overlay) drawMosaic(p *ui.Painter, a annotation) {
	if o.src == nil {
		return
	}
	r := annotationRect(a)
	if r.W < 1 || r.H < 1 {
		return
	}
	bw, bh := o.bmp.Size()
	if bw == 0 || bh == 0 {
		return
	}
	spx := float64(bw) / float64(o.dipW)
	spy := float64(bh) / float64(o.dipH)
	for y := r.Y; y < r.Y+r.H; y += mosaicBlock {
		for x := r.X; x < r.X+r.W; x += mosaicBlock {
			w := math.Min(mosaicBlock, r.X+r.W-x)
			h := math.Min(mosaicBlock, r.Y+r.H-y)
			sx := int((x + w/2) * spx)
			sy := int((y + h/2) * spy)
			sx = max(0, min(sx, bw-1))
			sy = max(0, min(sy, bh-1))
			c := o.src.RGBAAt(sx, sy)
			p.Fill(ui.Rect{X: float32(x), Y: float32(y), W: float32(w), H: float32(h)},
				sty.RGB(c.R, c.G, c.B), 0)
		}
	}
}

// handlePoints returns the eight selection handles in the order used by
// hitHandle and resize.
func handlePoints(r rectF) [8]ui.Point {
	x0, y0 := float32(r.X), float32(r.Y)
	x1, y1 := float32(r.X+r.W), float32(r.Y+r.H)
	mx, my := (x0+x1)/2, (y0+y1)/2
	return [8]ui.Point{
		{X: x0, Y: y0}, {X: mx, Y: y0}, {X: x1, Y: y0},
		{X: x0, Y: my}, {X: x1, Y: my},
		{X: x0, Y: y1}, {X: mx, Y: y1}, {X: x1, Y: y1},
	}
}

func hitHandle(r rectF, x, y float32) int {
	const reach = 7
	for i, p := range handlePoints(r) {
		if math.Abs(float64(p.X-x)) <= reach && math.Abs(float64(p.Y-y)) <= reach {
			return i
		}
	}
	return -1
}
