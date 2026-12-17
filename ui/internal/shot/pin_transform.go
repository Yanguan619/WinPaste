//go:build !noscreencapture

package shot

import (
	"image"
	"image/color"
)

// pinTransform applies one of the pinned-image shortcuts. It always starts
// from the current image, so repeated presses compose like PixPin does.
func pinTransform(src *image.RGBA, key int) *image.RGBA {
	if src == nil {
		return nil
	}
	switch key {
	case 1:
		return rotatePin(src, true)
	case 2:
		return rotatePin(src, false)
	case 3:
		return flipPin(src, true)
	case 4:
		return flipPin(src, false)
	case 5:
		return mapPin(src, func(r, g, b uint8) (uint8, uint8, uint8) {
			v := uint8((int(r)*299 + int(g)*587 + int(b)*114) / 1000)
			return v, v, v
		})
	case 6:
		return mapPin(src, func(r, g, b uint8) (uint8, uint8, uint8) {
			return 255 - r, 255 - g, 255 - b
		})
	case 7:
		return mapPin(src, func(r, g, b uint8) (uint8, uint8, uint8) {
			return brighten(r, 22), brighten(g, 22), brighten(b, 22)
		})
	case 8:
		return mapPin(src, func(r, g, b uint8) (uint8, uint8, uint8) {
			return darken(r, 22), darken(g, 22), darken(b, 22)
		})
	default:
		return cloneRGBA(src)
	}
}

func rotatePin(src *image.RGBA, clockwise bool) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, h, w))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := src.RGBAAt(b.Min.X+x, b.Min.Y+y)
			if clockwise {
				out.SetRGBA(h-1-y, x, c)
			} else {
				out.SetRGBA(y, w-1-x, c)
			}
		}
	}
	return out
}

func flipPin(src *image.RGBA, horizontal bool) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := src.RGBAAt(b.Min.X+x, b.Min.Y+y)
			if horizontal {
				out.SetRGBA(w-1-x, y, c)
			} else {
				out.SetRGBA(x, h-1-y, c)
			}
		}
	}
	return out
}

func mapPin(src *image.RGBA, fn func(r, g, b uint8) (uint8, uint8, uint8)) *image.RGBA {
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			c := src.RGBAAt(b.Min.X+x, b.Min.Y+y)
			r, g, bl := fn(c.R, c.G, c.B)
			out.SetRGBA(x, y, color.RGBA{R: r, G: g, B: bl, A: c.A})
		}
	}
	return out
}

func brighten(v uint8, n int) uint8 {
	return uint8(min(255, int(v)+n))
}

func darken(v uint8, n int) uint8 {
	return uint8(max(0, int(v)-n))
}
