//go:build !noscreencapture

package shot

import "image"

// rectF is a rectangle in DIPs, relative to the overlay window.
type rectF struct {
	X, Y, W, H float64
}

func (r rectF) empty() bool { return r.W < 1 || r.H < 1 }

// normalize turns two drag corners into a positive rectangle.
func normalize(x0, y0, x1, y1 float64) rectF {
	if x1 < x0 {
		x0, x1 = x1, x0
	}
	if y1 < y0 {
		y0, y1 = y1, y0
	}
	return rectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// clampRect keeps a rectangle inside a w×h box.
func clampRect(r rectF, w, h float64) rectF {
	x0 := max(0, min(r.X, w))
	y0 := max(0, min(r.Y, h))
	x1 := max(0, min(r.X+r.W, w))
	y1 := max(0, min(r.Y+r.H, h))
	if x1 < x0 {
		x0, x1 = x1, x0
	}
	if y1 < y0 {
		y0, y1 = y1, y0
	}
	return rectF{X: x0, Y: y0, W: x1 - x0, H: y1 - y0}
}

// toolbarPos places a tw×th toolbar above the selection, flipping below it
// when there is no room above, always inside the window.
func toolbarPos(sel rectF, winW, winH, tw, th float64) (float32, float32) {
	x := sel.X + sel.W - tw
	// Most selections are dragged from top-left to bottom-right, ending at
	// the bottom-right corner: put the toolbar just below the selection and
	// right-aligned, so it lands next to where the hand already is, then
	// flip above only when the screen edge leaves no room.
	y := sel.Y + sel.H + 8
	if y+th > winH-8 {
		y = sel.Y - th - 8
	}
	x = max(8, min(x, winW-tw-8))
	y = max(8, min(y, winH-th-8))
	return float32(x), float32(y)
}

// cropRGBA copies the pixels of r out of src into a new image, so the full
// screenshot can be dropped while a pinned image stays alive.
func cropRGBA(src *image.RGBA, r image.Rectangle) *image.RGBA {
	r = r.Intersect(src.Bounds())
	if r.Empty() {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	for y := 0; y < r.Dy(); y++ {
		copy(out.Pix[y*out.Stride:y*out.Stride+r.Dx()*4],
			src.Pix[(r.Min.Y+y-src.Rect.Min.Y)*src.Stride+(r.Min.X-src.Rect.Min.X)*4:])
	}
	return out
}

// dibBytes packs img as a CF_DIB payload: a BITMAPINFOHEADER followed by
// bottom-up BGRA rows, the layout every Windows image consumer reads.
func dibBytes(img *image.RGBA) []byte {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	const header = 40
	out := make([]byte, header+w*h*4)
	put32 := func(off int, v uint32) {
		out[off+0] = byte(v)
		out[off+1] = byte(v >> 8)
		out[off+2] = byte(v >> 16)
		out[off+3] = byte(v >> 24)
	}
	put16 := func(off int, v uint16) {
		out[off+0] = byte(v)
		out[off+1] = byte(v >> 8)
	}
	put32(0, header)
	put32(4, uint32(w))
	put32(8, uint32(h))
	put16(12, 1)
	put16(14, 32)
	put32(16, 0) // BI_RGB
	put32(20, uint32(w*h*4))
	for y := 0; y < h; y++ {
		src := img.PixOffset(0, h-1-y)
		dst := header + y*w*4
		for x := 0; x < w; x++ {
			out[dst+0] = img.Pix[src+2]
			out[dst+1] = img.Pix[src+1]
			out[dst+2] = img.Pix[src+0]
			out[dst+3] = 0
			src += 4
			dst += 4
		}
	}
	return out
}
