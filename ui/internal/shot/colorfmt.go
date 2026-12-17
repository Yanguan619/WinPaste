//go:build !noscreencapture

package shot

import (
	"fmt"
	"image/color"
	"math"
)

// colorFormat is the notation the magnifier's swatch cycles through.
type colorFormat int

const (
	formatHEX colorFormat = iota
	formatRGB
	formatHSL
	formatHSV
	formatCMYK
	formatOkLch
	formatCount
)

func (f colorFormat) next() colorFormat { return (f + 1) % formatCount }

func (f colorFormat) label() string {
	switch f {
	case formatRGB:
		return "RGB"
	case formatHSL:
		return "HSL"
	case formatHSV:
		return "HSV"
	case formatCMYK:
		return "CMYK"
	case formatOkLch:
		return "OkLch"
	default:
		return "HEX"
	}
}

// formatColor renders c in f. The screenshot layer is opaque, so alpha is
// omitted from every notation.
func formatColor(c color.RGBA, f colorFormat) string {
	r := float64(c.R) / 255
	g := float64(c.G) / 255
	b := float64(c.B) / 255
	switch f {
	case formatRGB:
		return fmt.Sprintf("rgb(%d, %d, %d)", c.R, c.G, c.B)
	case formatHSL:
		h, s, l := rgbToHSL(r, g, b)
		return fmt.Sprintf("hsl(%d, %d%%, %d%%)", round(h), round(s*100), round(l*100))
	case formatHSV:
		h, s, v := rgbToHSV(r, g, b)
		return fmt.Sprintf("hsv(%d, %d%%, %d%%)", round(h), round(s*100), round(v*100))
	case formatCMYK:
		cy, m, y, k := rgbToCMYK(r, g, b)
		return fmt.Sprintf("cmyk(%d%%, %d%%, %d%%, %d%%)",
			round(cy*100), round(m*100), round(y*100), round(k*100))
	case formatOkLch:
		l, ch, hue := rgbToOkLch(r, g, b)
		return fmt.Sprintf("oklch(%.1f%% %.3f %.1f)", l*100, ch, hue)
	default:
		return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
	}
}

func round(v float64) int { return int(math.Round(v)) }

func rgbToHSL(r, g, b float64) (h, s, l float64) {
	maxC := math.Max(r, math.Max(g, b))
	minC := math.Min(r, math.Min(g, b))
	l = (maxC + minC) / 2
	if maxC == minC {
		return 0, 0, l
	}
	d := maxC - minC
	if l > 0.5 {
		s = d / (2 - maxC - minC)
	} else {
		s = d / (maxC + minC)
	}
	switch maxC {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	return h * 60, s, l
}

func rgbToHSV(r, g, b float64) (h, s, v float64) {
	maxC := math.Max(r, math.Max(g, b))
	minC := math.Min(r, math.Min(g, b))
	v = maxC
	if maxC <= 0 {
		return 0, 0, 0
	}
	d := maxC - minC
	s = d / maxC
	if d == 0 {
		return 0, 0, v
	}
	switch maxC {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	return h * 60, s, v
}

func rgbToCMYK(r, g, b float64) (c, m, y, k float64) {
	k = 1 - math.Max(r, math.Max(g, b))
	if k >= 1 {
		return 0, 0, 0, 1
	}
	c = (1 - r - k) / (1 - k)
	m = (1 - g - k) / (1 - k)
	y = (1 - b - k) / (1 - k)
	return c, m, y, k
}

func srgbToLinear(v float64) float64 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

// rgbToOkLch converts sRGB to OkLch through OkLab's LMS matrices. It is the
// perceptual notation PixPin-style pickers expose; no color profile magic.
func rgbToOkLch(r, g, b float64) (l, c, h float64) {
	r, g, b = srgbToLinear(r), srgbToLinear(g), srgbToLinear(b)
	ll := 0.4122214708*r + 0.5363325363*g + 0.0514459929*b
	mm := 0.2119034982*r + 0.6806995451*g + 0.1073969566*b
	ss := 0.0883024619*r + 0.2817188376*g + 0.6299787005*b
	l_ := math.Cbrt(ll)
	m_ := math.Cbrt(mm)
	s_ := math.Cbrt(ss)

	L := 0.2104542553*l_ + 0.7936177850*m_ - 0.0040720468*s_
	a := 1.9779984951*l_ - 2.4285922050*m_ + 0.4505937099*s_
	bb := 0.0259040371*l_ + 0.7827717662*m_ - 0.8086757660*s_
	c = math.Hypot(a, bb)
	h = math.Atan2(bb, a) * 180 / math.Pi
	if h < 0 {
		h += 360
	}
	return L, c, h
}

// colorAt physically samples the captured image under a DIP point.
func (o *overlay) colorAt(x, y float32) color.RGBA {
	if o == nil || o.src == nil || o.bmp == nil {
		return color.RGBA{A: 255}
	}
	bw, bh := o.bmp.Size()
	if bw == 0 || bh == 0 || o.dipW <= 0 || o.dipH <= 0 {
		return color.RGBA{A: 255}
	}
	px := int(float64(x) * float64(bw) / float64(o.dipW))
	py := int(float64(y) * float64(bh) / float64(o.dipH))
	px = max(0, min(px, bw-1))
	py = max(0, min(py, bh-1))
	return o.src.RGBAAt(px, py)
}
