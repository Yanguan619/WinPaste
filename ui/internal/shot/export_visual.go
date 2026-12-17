//go:build !noscreencapture

package shot

import (
	"image"
	"image/color"
	"math"

	"github.com/egoist/mygo/ui"
)

// applyVisuals applies the visual options (shape mask, rounded corners,
// border, shadow) after annotations are baked. It returns a new image when
// the shadow pads the result.
func (o *overlay) applyVisuals(img *image.RGBA) *image.RGBA {
	o.exportPad = 0
	if img == nil {
		return nil
	}
	opts := defaultOptions()
	if o.mgr != nil {
		opts = o.mgr.opts
	}
	sx, sy := o.scaleX(), o.scaleY()
	scale := math.Max(sx, sy)
	if scale <= 0 {
		scale = 1
	}

	if o.shotMode == modePolygon && len(o.poly) >= 3 {
		maskPolygon(img, o.poly, o.sel, sx, sy)
	} else if o.shotMode == modeFree && len(o.free) >= 3 {
		maskPolygon(img, o.free, o.sel, sx, sy)
	}

	radius := opts.Corner * scale
	if radius > 0 {
		roundAlpha(img, radius)
	}
	if opts.Border {
		drawInsetBorder(img, max(1, int(math.Round(scale))),
			color.RGBA{60, 64, 72, 255})
	}
	if opts.Shadow {
		pad := int(math.Round(18 * scale))
		out := addShadow(img, pad, radius, scale)
		o.exportPad = float64(pad) / scale
		return out
	}
	return img
}

// roundAlpha clears the alpha outside a rounded rectangle.
func roundAlpha(img *image.RGBA, radius float64) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	r := math.Min(radius, math.Min(float64(w), float64(h))/2)
	if r <= 0 {
		return
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			px := float64(x) + 0.5
			py := float64(y) + 0.5
			if px >= r && px <= float64(w)-r || py >= r && py <= float64(h)-r {
				continue
			}
			cx := math.Min(math.Max(px, r), float64(w)-r)
			cy := math.Min(math.Max(py, r), float64(h)-r)
			if math.Hypot(px-cx, py-cy) > r {
				i := img.PixOffset(x, y)
				img.Pix[i+3] = 0
			}
		}
	}
}

func drawInsetBorder(img *image.RGBA, width int, c color.RGBA) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if width <= 0 || w <= 2*width || h <= 2*width {
		return
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x >= width && x < w-width && y >= width && y < h-width {
				continue
			}
			i := img.PixOffset(x, y)
			if img.Pix[i+3] == 0 {
				continue
			}
			img.Pix[i+0] = c.R
			img.Pix[i+1] = c.G
			img.Pix[i+2] = c.B
			img.Pix[i+3] = c.A
		}
	}
}

// addShadow pads the image and paints a soft dark frame behind it.
func addShadow(img *image.RGBA, pad int, radius, scale float64) *image.RGBA {
	if pad <= 0 {
		return img
	}
	w, h := img.Rect.Dx(), img.Rect.Dy()
	out := image.NewRGBA(image.Rect(0, 0, w+2*pad, h+2*pad))
	// A few expanding rounded rectangles approximate a blur.
	layers := 4
	for i := layers; i >= 1; i-- {
		spread := int(float64(pad) * float64(i) / float64(layers))
		alpha := uint8(18 + 12*(layers-i))
		fillRounded(out, image.Rect(pad-spread, pad-spread+int(3*scale),
			pad+w+spread, pad+h+spread+int(3*scale)), radius+float64(spread),
			color.RGBA{0, 0, 0, alpha})
	}
	for y := 0; y < h; y++ {
		copy(out.Pix[out.PixOffset(pad, pad+y):out.PixOffset(pad+w, pad+y)],
			img.Pix[img.PixOffset(0, y):img.PixOffset(w, y)])
	}
	return out
}

func fillRounded(dst *image.RGBA, r image.Rectangle, radius float64, c color.RGBA) {
	r = r.Intersect(dst.Rect)
	if r.Empty() {
		return
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			px := float64(x - r.Min.X)
			py := float64(y - r.Min.Y)
			w, h := float64(r.Dx()), float64(r.Dy())
			rad := math.Min(radius, math.Min(w, h)/2)
			cx := math.Min(math.Max(px, rad), w-rad)
			cy := math.Min(math.Max(py, rad), h-rad)
			if math.Hypot(px-cx, py-cy) > rad {
				continue
			}
			i := dst.PixOffset(x, y)
			a := float64(c.A) / 255
			dst.Pix[i+0] = uint8(float64(dst.Pix[i+0])*(1-a) + float64(c.R)*a)
			dst.Pix[i+1] = uint8(float64(dst.Pix[i+1])*(1-a) + float64(c.G)*a)
			dst.Pix[i+2] = uint8(float64(dst.Pix[i+2])*(1-a) + float64(c.B)*a)
			if dst.Pix[i+3] < c.A {
				dst.Pix[i+3] = c.A
			}
		}
	}
}

// maskPolygon clears pixels outside a freehand/polygon selection.
func maskPolygon(img *image.RGBA, points []ui.Point, sel rectF, sx, sy float64) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	poly := make([][2]float64, len(points))
	for i, p := range points {
		poly[i] = [2]float64{(float64(p.X) - sel.X) * sx, (float64(p.Y) - sel.Y) * sy}
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if !pointInPolygon(float64(x)+0.5, float64(y)+0.5, poly) {
				i := img.PixOffset(x, y)
				img.Pix[i+3] = 0
			}
		}
	}
}

func pointInPolygon(x, y float64, poly [][2]float64) bool {
	inside := false
	j := len(poly) - 1
	for i := 0; i < len(poly); i++ {
		xi, yi := poly[i][0], poly[i][1]
		xj, yj := poly[j][0], poly[j][1]
		if (yi > y) != (yj > y) && x < (xj-xi)*(y-yi)/(yj-yi)+xi {
			inside = !inside
		}
		j = i
	}
	return inside
}
