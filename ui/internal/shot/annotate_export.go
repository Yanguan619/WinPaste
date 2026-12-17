//go:build !noscreencapture

package shot

import (
	"image"
	"image/color"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

type exportText struct {
	text    string
	x, y    float64
	size    float64
	white   bool
	gray    bool
	ink     color.RGBA
	box     rectF
	bold    bool
	italic  bool
	outline bool
	family  string
	wrap    float64
	bg      color.RGBA
}

// renderSelection crops the selected pixels and bakes every annotation into
// them. Preview and export share rectF/annotation coordinates; the only
// difference is the DIP-to-physical scale applied here.
func (o *overlay) renderSelection() (image.Rectangle, *image.RGBA) {
	r, img := o.cropRect()
	if img == nil {
		return image.Rectangle{}, nil
	}
	bw, bh := o.bmp.Size()
	if bw == 0 || bh == 0 || o.dipW == 0 || o.dipH == 0 {
		return r, img
	}
	sx := float64(bw) / float64(o.dipW)
	sy := float64(bh) / float64(o.dipH)
	var marks []annotation
	marks = append(marks, o.annots...)
	if o.draft != nil {
		marks = append(marks, *o.draft)
	}
	drawExportAnnotations(img, marks, o.sel, sx, sy)
	return r, o.applyVisuals(img)
}

func drawExportAnnotations(dst *image.RGBA, marks []annotation, sel rectF, sx, sy float64) {
	scale := (sx + sy) / 2
	var texts []exportText
	for i := range marks {
		a := &marks[i]
		switch a.kind {
		case toolRect:
			r := annotationRect(*a)
			drawExportRect(dst, r, sel, sx, sy, annotationStroke(*a)*scale, annotationInkOf(*a))
		case toolEllipse:
			r := annotationRect(*a)
			drawExportEllipse(dst, r, sel, sx, sy, annotationStroke(*a)*scale, annotationInkOf(*a))
		case toolArrow:
			drawExportArrowEx(dst, *a, sel, sx, sy, annotationStroke(*a)*scale)
			if a.label != "" {
				mid := arrowPoints(*a)[len(arrowPoints(*a))/2]
				mx := (float64(mid.X) - sel.X) * sx
				my := (float64(mid.Y) - sel.Y) * sy
				texts = append(texts, exportText{
					text: a.label, x: mx, y: my - 20*scale, size: 11 * scale,
					white: true,
					box: rectF{X: mx - 60*scale, Y: my - 22*scale,
						W: 120 * scale, H: 18 * scale},
				})
			}
		case toolPen, toolPolyline:
			drawExportStroke(dst, a.points, sel, sx, sy, annotationStroke(*a)*scale, annotationInkOf(*a))
		case toolHighlighter:
			drawExportHighlighter(dst, a.points, sel, sx, sy, highlighterWidth*scale, color.RGBA{255, 214, 10, 82})
		case toolText:
			if a.text == "" {
				continue
			}
			size := a.size
			if size <= 0 {
				size = textFontSize
			}
			wrap := a.wrap
			if wrap <= 0 {
				wrap = textWrapDIP(sel.W)
			}
			if a.bg.A != 0 {
				perLine := max(1, int(math.Floor(wrap/(size*0.62))))
				lines, cols := 0, 0
				for _, line := range strings.Split(a.text, "\n") {
					n := len([]rune(line))
					lines += max(1, (n+perLine-1)/perLine)
					cols = max(cols, min(n, perLine))
				}
				bw := float64(cols)*size*0.62 + 12
				bh := float64(lines)*size*1.28 + 8
				x := (float64(a.a.X)-sel.X)*sx - 6
				y := (float64(a.a.Y)-sel.Y)*sy - 4
				fillExportRect(dst, x, y, bw*scale, bh*scale, a.bg)
			}
			texts = append(texts, exportText{
				text: a.text,
				x:    (float64(a.a.X) - sel.X) * sx,
				y:    (float64(a.a.Y) - sel.Y) * sy,
				size: size * scale,
				bold: a.bold, italic: a.italic, outline: a.outline,
				family: textFamilyOf(a.family),
				wrap:   wrap * scale,
				ink:    annotationInkOf(*a),
			})
		case toolNumber:
			cx := (float64(a.a.X) - sel.X) * sx
			cy := (float64(a.a.Y) - sel.Y) * sy
			radius := numberRadiusOf(*a) * scale
			drawExportCircle(dst, cx, cy, radius, annotationInkOf(*a))
			texts = append(texts, exportText{
				text:  itoa(a.number),
				x:     cx,
				y:     cy - 8.5*scale,
				size:  13 * scale,
				white: true,
				box:   rectF{X: cx - radius, Y: cy - radius, W: radius * 2, H: radius * 2},
			})
			if len(a.points) >= 2 {
				x1 := (float64(a.points[1].X) - sel.X) * sx
				y1 := (float64(a.points[1].Y) - sel.Y) * sy
				drawExportDashedLine(dst, cx, cy, x1, y1, 1.4*scale, color.RGBA{255, 255, 255, 220})
				if a.label != "" {
					texts = append(texts, exportText{
						text: a.label, x: x1 + 6*scale, y: y1 - 8*scale,
						size: 12 * scale, white: true,
						box: rectF{X: x1 + 2, Y: y1 - 12*scale,
							W: float64(len([]rune(a.label)))*8*scale + 8, H: 20 * scale},
					})
				}
			}
		case toolMosaic:
			drawExportMosaic(dst, *a, sel, sx, sy, scale)
		case toolSpotlight:
			drawExportSpotlight(dst, *a, sel, sx, sy)
		case toolWatermark:
			texts = append(texts, watermarkTexts(*a, sel, sx, sy, scale)...)
		case toolMagnifier:
			drawExportZoom(dst, *a, sel, sx, sy)
		}
	}
	if len(texts) > 0 {
		drawExportTexts(dst, texts)
	}
}

func drawExportRect(dst *image.RGBA, r rectF, sel rectF, sx, sy, width float64, c color.RGBA) {
	x0 := (r.X - sel.X) * sx
	y0 := (r.Y - sel.Y) * sy
	x1 := (r.X + r.W - sel.X) * sx
	y1 := (r.Y + r.H - sel.Y) * sy
	drawExportLine(dst, x0, y0, x1, y0, width, c)
	drawExportLine(dst, x1, y0, x1, y1, width, c)
	drawExportLine(dst, x1, y1, x0, y1, width, c)
	drawExportLine(dst, x0, y1, x0, y0, width, c)
}

func drawExportEllipse(dst *image.RGBA, r rectF, sel rectF, sx, sy, width float64, c color.RGBA) {
	cx := (r.X + r.W/2 - sel.X) * sx
	cy := (r.Y + r.H/2 - sel.Y) * sy
	rx := r.W / 2 * sx
	ry := r.H / 2 * sy
	const steps = 180
	px, py := cx+rx, cy
	for i := 1; i <= steps; i++ {
		t := float64(i) / steps * 2 * math.Pi
		x := cx + rx*math.Cos(t)
		y := cy + ry*math.Sin(t)
		drawExportLine(dst, px, py, x, y, width, c)
		px, py = x, y
	}
}

func drawExportArrow(dst *image.RGBA, a annotation, sel rectF, sx, sy, width float64) {
	x0 := (float64(a.a.X) - sel.X) * sx
	y0 := (float64(a.a.Y) - sel.Y) * sy
	x1 := (float64(a.b.X) - sel.X) * sx
	y1 := (float64(a.b.Y) - sel.Y) * sy
	ink := annotationInkOf(a)
	drawExportLine(dst, x0, y0, x1, y1, width, ink)

	dx, dy := x1-x0, y1-y0
	length := math.Hypot(dx, dy)
	if length < 1 {
		return
	}
	ux, uy := dx/length, dy/length
	head := math.Min(18*sx, length*0.45)
	half := head * 0.52
	bx, by := x1-ux*head, y1-uy*head
	p0 := [2]float64{x1, y1}
	p1 := [2]float64{bx - uy*half, by + ux*half}
	p2 := [2]float64{bx + uy*half, by - ux*half}
	fillExportTriangle(dst, p0, p1, p2, ink)
}

func drawExportArrowEx(dst *image.RGBA, a annotation, sel rectF, sx, sy, width float64) {
	pts := arrowPoints(a)
	if len(pts) < 2 {
		return
	}
	conv := make([]ui.Point, len(pts))
	ink := annotationInkOf(a)
	for i, pt := range pts {
		conv[i] = ui.Point{X: float32((float64(pt.X) - sel.X) * sx),
			Y: float32((float64(pt.Y) - sel.Y) * sy)}
	}
	for i := 1; i < len(conv); i++ {
		x0 := float64(conv[i-1].X)
		y0 := float64(conv[i-1].Y)
		x1 := float64(conv[i].X)
		y1 := float64(conv[i].Y)
		if a.style == 4 && i%2 == 0 {
			continue
		}
		drawExportLine(dst, x0, y0, x1, y1, width, ink)
	}
	head := func(from, to ui.Point, filled bool) {
		dx := float64(to.X - from.X)
		dy := float64(to.Y - from.Y)
		l := math.Hypot(dx, dy)
		if l < 1 {
			return
		}
		ux, uy := dx/l, dy/l
		hl := math.Min(18*math.Max(sx, sy), l*0.6)
		half := hl * 0.5
		tx, ty := float64(to.X), float64(to.Y)
		bx, by := tx-ux*hl, ty-uy*hl
		left := [2]float64{bx - uy*half, by + ux*half}
		right := [2]float64{bx + uy*half, by - ux*half}
		if !filled {
			drawExportLine(dst, tx, ty, left[0], left[1], width, ink)
			drawExportLine(dst, tx, ty, right[0], right[1], width, ink)
			return
		}
		fillExportTriangle(dst, [2]float64{tx, ty}, left, right, ink)
	}
	end := len(conv) - 1
	head(conv[max(0, end-2)], conv[end], a.style != 1)
	if a.style == 2 {
		head(conv[min(2, end)], conv[0], true)
	}
	if a.style == 3 {
		// End ticks and the measured length.
		dx := float64(conv[end].X - conv[0].X)
		dy := float64(conv[end].Y - conv[0].Y)
		l := math.Hypot(dx, dy)
		if l > 1 {
			nx, ny := -dy/l*7, dx/l*7
			drawExportLine(dst, float64(conv[0].X)-nx, float64(conv[0].Y)-ny,
				float64(conv[0].X)+nx, float64(conv[0].Y)+ny, width, ink)
		}
	}
	if a.label != "" {
		mid := conv[len(conv)/2]
		fillExportRect(dst, float64(mid.X)-4, float64(mid.Y)-20*math.Max(sx, sy),
			float64(len([]rune(a.label)))*7*math.Max(sx, sy)+10, 18*math.Max(sx, sy),
			color.RGBA{20, 22, 26, 230})
	}
}

func drawExportDashedLine(dst *image.RGBA, x0, y0, x1, y1, width float64, c color.RGBA) {
	dx, dy := x1-x0, y1-y0
	l := math.Hypot(dx, dy)
	if l < 1 {
		return
	}
	ux, uy := dx/l, dy/l
	for d := 0.0; d < l; d += 10 {
		e := math.Min(l, d+6)
		drawExportLine(dst, x0+ux*d, y0+uy*d, x0+ux*e, y0+uy*e, width, c)
	}
}

func fillExportRect(dst *image.RGBA, x, y, w, h float64, c color.RGBA) {
	x0 := max(0, int(math.Floor(x)))
	y0 := max(0, int(math.Floor(y)))
	x1 := min(dst.Rect.Dx(), int(math.Ceil(x+w)))
	y1 := min(dst.Rect.Dy(), int(math.Ceil(y+h)))
	for py := y0; py < y1; py++ {
		for px := x0; px < x1; px++ {
			blendPixel(dst, px, py, c, 1)
		}
	}
}

func watermarkTexts(a annotation, sel rectF, sx, sy, scale float64) []exportText {
	text := a.text
	if text == "" {
		text = time.Now().Format("2006-01-02 15:04")
	}
	size := a.size
	if size <= 0 {
		size = 22
	}
	alpha := a.opacity
	if alpha <= 0 {
		alpha = 0.62
	}
	ink := a.ink
	if ink.A == 0 && ink.R == 0 && ink.G == 0 && ink.B == 0 {
		ink = color.RGBA{R: 255, G: 255, B: 255}
	}
	ink.A = uint8(alpha * 255)
	w := sel.W * sx
	h := sel.H * sy
	line := float64(len([]rune(text))) * size * 0.62 * scale
	tw := line
	th := size * 1.2 * scale
	var out []exportText
	if a.style == 9 {
		for y := 14.0; y < h-th; y += th + 30*scale {
			for x := 14.0; x < w-tw; x += tw + 40*scale {
				out = append(out, exportText{text: text, x: x, y: y, size: size * scale, ink: ink})
			}
		}
		return out
	}
	pos := max(0, min(a.style, 8))
	margin := 14 * scale
	colIdx, rowIdx := pos%3, pos/3
	x := margin
	if colIdx == 1 {
		x = (w - tw) / 2
	} else if colIdx == 2 {
		x = w - tw - margin
	}
	y := margin
	if rowIdx == 1 {
		y = (h - th) / 2
	} else if rowIdx == 2 {
		y = h - th - margin
	}
	return append(out, exportText{text: text, x: x, y: y, size: size * scale, ink: ink})
}

func drawExportStroke(dst *image.RGBA, points []ui.Point, sel rectF, sx, sy, width float64, c color.RGBA) {
	if len(points) < 2 {
		return
	}
	for i := 1; i < len(points); i++ {
		x0 := (float64(points[i-1].X) - sel.X) * sx
		y0 := (float64(points[i-1].Y) - sel.Y) * sy
		x1 := (float64(points[i].X) - sel.X) * sx
		y1 := (float64(points[i].Y) - sel.Y) * sy
		drawExportLine(dst, x0, y0, x1, y1, width, c)
	}
}

// drawExportHighlighter lays translucent ink once: overlapping round joins
// would otherwise make the stroke darker where segments meet. It keeps the
// greatest coverage per pixel and blends the color a single time.
func drawExportHighlighter(dst *image.RGBA, points []ui.Point, sel rectF, sx, sy, width float64, c color.RGBA) {
	if len(points) < 2 {
		return
	}
	radius := width / 2
	type seg struct{ x0, y0, x1, y1 float64 }
	segs := make([]seg, 0, len(points)-1)
	loX, loY := math.Inf(1), math.Inf(1)
	hiX, hiY := math.Inf(-1), math.Inf(-1)
	for i := 1; i < len(points); i++ {
		s := seg{
			x0: (float64(points[i-1].X) - sel.X) * sx,
			y0: (float64(points[i-1].Y) - sel.Y) * sy,
			x1: (float64(points[i].X) - sel.X) * sx,
			y1: (float64(points[i].Y) - sel.Y) * sy,
		}
		segs = append(segs, s)
		loX = math.Min(loX, math.Min(s.x0, s.x1))
		hiX = math.Max(hiX, math.Max(s.x0, s.x1))
		loY = math.Min(loY, math.Min(s.y0, s.y1))
		hiY = math.Max(hiY, math.Max(s.y0, s.y1))
	}
	x0 := max(0, int(math.Floor(loX-radius-1)))
	y0 := max(0, int(math.Floor(loY-radius-1)))
	x1 := min(dst.Rect.Dx(), int(math.Ceil(hiX+radius+1)))
	y1 := min(dst.Rect.Dy(), int(math.Ceil(hiY+radius+1)))
	if x1 <= x0 || y1 <= y0 {
		return
	}
	w := x1 - x0
	cov := make([]float64, w*(y1-y0))
	for _, s := range segs {
		sx0 := max(x0, int(math.Floor(math.Min(s.x0, s.x1)-radius-1)))
		sx1 := min(x1, int(math.Ceil(math.Max(s.x0, s.x1)+radius+1)))
		sy0 := max(y0, int(math.Floor(math.Min(s.y0, s.y1)-radius-1)))
		sy1 := min(y1, int(math.Ceil(math.Max(s.y0, s.y1)+radius+1)))
		for y := sy0; y < sy1; y++ {
			for x := sx0; x < sx1; x++ {
				d := distanceToSegment(float64(x)+0.5, float64(y)+0.5, s.x0, s.y0, s.x1, s.y1)
				if v := clamp01(radius + 0.5 - d); v > cov[(y-y0)*w+(x-x0)] {
					cov[(y-y0)*w+(x-x0)] = v
				}
			}
		}
	}
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if v := cov[(y-y0)*w+(x-x0)]; v > 0 {
				blendPixel(dst, x, y, c, v)
			}
		}
	}
}

func drawExportMosaic(dst *image.RGBA, a annotation, sel rectF, sx, sy, scale float64) {
	r := annotationRect(a)
	x0 := int(math.Floor((r.X - sel.X) * sx))
	y0 := int(math.Floor((r.Y - sel.Y) * sy))
	x1 := int(math.Ceil((r.X + r.W - sel.X) * sx))
	y1 := int(math.Ceil((r.Y + r.H - sel.Y) * sy))
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > dst.Rect.Dx() {
		x1 = dst.Rect.Dx()
	}
	if y1 > dst.Rect.Dy() {
		y1 = dst.Rect.Dy()
	}
	block := max(2, int(math.Round(mosaicBlock*scale)))
	for by := y0; by < y1; by += block {
		for bx := x0; bx < x1; bx += block {
			ye := min(by+block, y1)
			xe := min(bx+block, x1)
			var rr, gg, bb, n uint32
			for y := by; y < ye; y++ {
				for x := bx; x < xe; x++ {
					i := dst.PixOffset(x, y)
					rr += uint32(dst.Pix[i])
					gg += uint32(dst.Pix[i+1])
					bb += uint32(dst.Pix[i+2])
					n++
				}
			}
			if n == 0 {
				continue
			}
			col := color.RGBA{uint8(rr / n), uint8(gg / n), uint8(bb / n), 255}
			for y := by; y < ye; y++ {
				for x := bx; x < xe; x++ {
					i := dst.PixOffset(x, y)
					dst.Pix[i] = col.R
					dst.Pix[i+1] = col.G
					dst.Pix[i+2] = col.B
					dst.Pix[i+3] = 255
				}
			}
		}
	}
}

func drawExportLine(dst *image.RGBA, x0, y0, x1, y1, width float64, c color.RGBA) {
	radius := width / 2
	lo := math.Max(0, math.Floor(math.Min(x0, x1)-radius-1))
	hi := math.Min(float64(dst.Rect.Dx()), math.Ceil(math.Max(x0, x1)+radius+1))
	top := math.Max(0, math.Floor(math.Min(y0, y1)-radius-1))
	bottom := math.Min(float64(dst.Rect.Dy()), math.Ceil(math.Max(y0, y1)+radius+1))
	for y := int(top); y < int(bottom); y++ {
		for x := int(lo); x < int(hi); x++ {
			d := distanceToSegment(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1)
			cov := clamp01(radius + 0.5 - d)
			if cov <= 0 {
				continue
			}
			blendPixel(dst, x, y, c, cov)
		}
	}
}

func distanceToSegment(px, py, x0, y0, x1, y1 float64) float64 {
	dx, dy := x1-x0, y1-y0
	if dx == 0 && dy == 0 {
		return math.Hypot(px-x0, py-y0)
	}
	t := ((px-x0)*dx + (py-y0)*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(px-(x0+t*dx), py-(y0+t*dy))
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func blendPixel(dst *image.RGBA, x, y int, c color.RGBA, cov float64) {
	if x < 0 || y < 0 || x >= dst.Rect.Dx() || y >= dst.Rect.Dy() {
		return
	}
	a := float64(c.A) / 255 * cov
	if a <= 0 {
		return
	}
	i := dst.PixOffset(x, y)
	dst.Pix[i+0] = uint8(float64(dst.Pix[i+0])*(1-a) + float64(c.R)*a)
	dst.Pix[i+1] = uint8(float64(dst.Pix[i+1])*(1-a) + float64(c.G)*a)
	dst.Pix[i+2] = uint8(float64(dst.Pix[i+2])*(1-a) + float64(c.B)*a)
	dst.Pix[i+3] = 255
}

func drawExportCircle(dst *image.RGBA, cx, cy, radius float64, c color.RGBA) {
	lo := int(math.Max(0, math.Floor(cx-radius-1)))
	hi := int(math.Min(float64(dst.Rect.Dx()), math.Ceil(cx+radius+1)))
	top := int(math.Max(0, math.Floor(cy-radius-1)))
	bottom := int(math.Min(float64(dst.Rect.Dy()), math.Ceil(cy+radius+1)))
	for y := top; y < bottom; y++ {
		for x := lo; x < hi; x++ {
			d := math.Hypot(float64(x)+0.5-cx, float64(y)+0.5-cy)
			cov := clamp01(radius + 0.5 - d)
			if cov > 0 {
				blendPixel(dst, x, y, c, cov)
			}
		}
	}
}

func fillExportTriangle(dst *image.RGBA, a, b, c [2]float64, col color.RGBA) {
	lo := int(math.Max(0, math.Floor(math.Min(a[0], math.Min(b[0], c[0])))-1))
	hi := int(math.Min(float64(dst.Rect.Dx()), math.Ceil(math.Max(a[0], math.Max(b[0], c[0])))+1))
	top := int(math.Max(0, math.Floor(math.Min(a[1], math.Min(b[1], c[1])))-1))
	bottom := int(math.Min(float64(dst.Rect.Dy()), math.Ceil(math.Max(a[1], math.Max(b[1], c[1])))+1))
	for y := top; y < bottom; y++ {
		for x := lo; x < hi; x++ {
			if pointInTriangle(float64(x)+0.5, float64(y)+0.5, a, b, c) {
				blendPixel(dst, x, y, col, 1)
			}
		}
	}
}

func pointInTriangle(px, py float64, a, b, c [2]float64) bool {
	d1 := (px-b[0])*(a[1]-b[1]) - (a[0]-b[0])*(py-b[1])
	d2 := (px-c[0])*(b[1]-c[1]) - (b[0]-c[0])*(py-c[1])
	d3 := (px-a[0])*(c[1]-a[1]) - (c[0]-a[0])*(py-a[1])
	hasNeg := d1 < 0 || d2 < 0 || d3 < 0
	hasPos := d1 > 0 || d2 > 0 || d3 > 0
	return !(hasNeg && hasPos)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// drawExportSpotlight dims everything except the spotlight shape.
func drawExportSpotlight(dst *image.RGBA, a annotation, sel rectF, sx, sy float64) {
	r := annotationRect(a)
	x0 := (r.X - sel.X) * sx
	y0 := (r.Y - sel.Y) * sy
	x1 := (r.X + r.W - sel.X) * sx
	y1 := (r.Y + r.H - sel.Y) * sy
	cx := (x0 + x1) / 2
	cy := (y0 + y1) / 2
	rx := math.Max(1, (x1-x0)/2)
	ry := math.Max(1, (y1-y0)/2)
	alpha := a.opacity
	if alpha <= 0 {
		alpha = 0.62
	}
	dim := color.RGBA{0, 0, 0, uint8(alpha * 255)}
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			inside := float64(x)+0.5 >= x0 && float64(x)+0.5 <= x1 &&
				float64(y)+0.5 >= y0 && float64(y)+0.5 <= y1
			if inside && a.style == 1 {
				dx := (float64(x) + 0.5 - cx) / rx
				dy := (float64(y) + 0.5 - cy) / ry
				inside = dx*dx+dy*dy <= 1
			}
			if !inside {
				blendPixel(dst, x, y, dim, 1)
			}
		}
	}
}

// drawExportZoom copies the pixels around a into a frame at b at 2.4x.
func drawExportZoom(dst *image.RGBA, a annotation, sel rectF, sx, sy float64) {
	const frame = 132.0
	zoom := a.size
	if zoom <= 0 {
		zoom = 2.4
	}
	zoom = math.Max(1.2, math.Min(6, zoom))
	fx := (float64(a.b.X) - sel.X) * sx
	fy := (float64(a.b.Y) - sel.Y) * sy
	fw := frame * sx
	fh := frame * sy
	w, h := dst.Rect.Dx(), dst.Rect.Dy()
	fx = math.Max(0, math.Min(fx, float64(w)-fw))
	fy = math.Max(0, math.Min(fy, float64(h)-fh))
	srcCX := (float64(a.a.X) - sel.X) * sx
	srcCY := (float64(a.a.Y) - sel.Y) * sy
	srcSideX := frame / zoom * sx
	srcSideY := frame / zoom * sy
	x0 := math.Max(0, srcCX-srcSideX/2)
	y0 := math.Max(0, srcCY-srcSideY/2)
	x1 := math.Min(float64(w), x0+srcSideX)
	y1 := math.Min(float64(h), y0+srcSideY)
	if x1-x0 < 1 || y1-y0 < 1 {
		return
	}
	base := append([]byte(nil), dst.Pix...)
	if a.style&4 != 0 {
		fillExportRect(dst, fx+6*sx, fy+6*sy, fw, fh, color.RGBA{0, 0, 0, 97})
	}
	copyW := int(fw)
	copyH := int(fh)
	for y := 0; y < copyH; y++ {
		for x := 0; x < copyW; x++ {
			ux := x0 + (x1-x0)*float64(x)/float64(max(1, copyW))
			uy := y0 + (y1-y0)*float64(y)/float64(max(1, copyH))
			sx0 := min(w-1, int(ux))
			sy0 := min(h-1, int(uy))
			si := dst.PixOffset(sx0, sy0)
			dx := int(fx) + x
			dy := int(fy) + y
			if dx < 0 || dy < 0 || dx >= w || dy >= h {
				continue
			}
			di := dst.PixOffset(dx, dy)
			dst.Pix[di+0] = base[si+0]
			dst.Pix[di+1] = base[si+1]
			dst.Pix[di+2] = base[si+2]
			dst.Pix[di+3] = 255
		}
	}
	// Leader line from the source point to the frame.
	lx := (float64(a.a.X) - sel.X) * sx
	ly := (float64(a.a.Y) - sel.Y) * sy
	drawExportCircle(dst, lx, ly, 4*math.Max(sx, sy), color.RGBA{255, 255, 255, 217})
	if a.style&2 != 0 {
		drawExportDashedLine(dst, lx, ly, fx, fy, 1.5*sx, color.RGBA{255, 255, 255, 190})
	} else {
		drawExportLine(dst, lx, ly, fx, fy, 1.5*sx, color.RGBA{255, 255, 255, 190})
	}
	if a.style&1 != 0 {
		rx, ry := fw/2, fh/2
		for y := 0; y < copyH; y++ {
			for x := 0; x < copyW; x++ {
				dx := (float64(x) - rx) / rx
				dy := (float64(y) - ry) / ry
				if dx*dx+dy*dy > 1 {
					px := int(fx) + x
					py := int(fy) + y
					if px < 0 || py < 0 || px >= w || py >= h {
						continue
					}
					di := dst.PixOffset(px, py)
					copy(dst.Pix[di:di+4], base[di:di+4])
				}
			}
		}
		drawExportEllipse(dst, rectF{X: fx, Y: fy, W: fw, H: fh}, rectF{}, 1, 1,
			2*sx, color.RGBA{255, 255, 255, 230})
	} else {
		drawExportRect(dst, rectF{X: fx, Y: fy, W: fw, H: fh}, rectF{}, 1, 1,
			2*sx, color.RGBA{255, 255, 255, 230})
	}
}
