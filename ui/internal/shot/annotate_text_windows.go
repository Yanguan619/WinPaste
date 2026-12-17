//go:build windows && !noscreencapture

package shot

import (
	"image"
	"log"
	"math"
	"syscall"
	"unsafe"
)

var (
	procSetBkMode    = shotGDI32.NewProc("SetBkMode")
	procSetTextColor = shotGDI32.NewProc("SetTextColor")
	procCreateFontW  = shotGDI32.NewProc("CreateFontW")
	procDrawTextW    = shotUser32.NewProc("DrawTextW")
)

const (
	transparentBk   = 1
	dtCenter        = 0x00000001
	dtVCenter       = 0x00000004
	dtWordBreak     = 0x00000010
	dtSingleLine    = 0x00000020
	dtNoPrefix      = 0x00000800
	fwMedium        = 500
	fwSemiBold      = 600
	antialiasedQual = 4
)

// drawExportTexts renders text with GDI so Chinese and input-method text keep
// working in the exported bitmap. The screenshot already is a DIB-shaped
// image; it is copied into a top-down 32bpp DIB section, drawn on, and copied
// back with alpha restored.
func drawExportTexts(img *image.RGBA, texts []exportText) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if w <= 0 || h <= 0 || len(texts) == 0 {
		return
	}
	screen, _, _ := procGetDC.Call(0)
	if screen == 0 {
		return
	}
	defer procReleaseDC.Call(0, screen)
	mem, _, _ := procCreateCompatibleDC.Call(screen)
	if mem == 0 {
		return
	}
	defer procDeleteDC.Call(mem)

	var info bitmapInfo
	info.header.size = uint32(unsafe.Sizeof(info.header))
	info.header.width = int32(w)
	info.header.height = -int32(h)
	info.header.planes = 1
	info.header.bitCount = 32
	info.header.sizeImage = uint32(w * h * 4)
	var bits unsafe.Pointer
	bitmap, _, err := procCreateDIBSection.Call(
		screen, uintptr(unsafe.Pointer(&info)), 0,
		uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == nil {
		log.Printf("shot: text DIB: %v", err)
		return
	}
	defer procDeleteObject.Call(bitmap)
	old, _, _ := procSelectObject.Call(mem, bitmap)
	defer procSelectObject.Call(mem, old)

	pix := unsafe.Slice((*byte)(bits), w*h*4)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := img.PixOffset(x, y)
			o := (y*w + x) * 4
			pix[o+0] = img.Pix[i+2]
			pix[o+1] = img.Pix[i+1]
			pix[o+2] = img.Pix[i+0]
			pix[o+3] = 0
		}
	}

	procSetBkMode.Call(mem, transparentBk)
	for _, t := range texts {
		if t.text == "" {
			continue
		}
		faceName := t.family
		if faceName == "" {
			faceName = defaultTextFamily
		}
		face, _ := syscall.UTF16PtrFromString(faceName)
		height := int32(-math.Round(t.size * 1.18))
		if height > -6 {
			height = -6
		}
		weight := fwMedium
		if t.white || t.gray {
			weight = fwSemiBold
		}
		if t.bold {
			weight = 700
		}
		var italic uintptr
		if t.italic {
			italic = 1
		}
		font, _, _ := procCreateFontW.Call(
			uintptr(height), 0, 0, 0, uintptr(weight),
			italic, 0, 0, 1 /* DEFAULT_CHARSET */, 0, 0,
			antialiasedQual, 0, uintptr(unsafe.Pointer(face)))
		if font == 0 {
			continue
		}
		oldFont, _, _ := procSelectObject.Call(mem, font)

		var cr uint32
		if t.ink.A != 0 {
			cr = uint32(t.ink.B)<<16 | uint32(t.ink.G)<<8 | uint32(t.ink.R)
		} else if t.white {
			cr = 0x00ffffff
		} else if t.gray {
			cr = 0x00808080
		} else {
			cr = 0x004d48e5 // COLORREF is 0x00BBGGRR.
		}
		procSetTextColor.Call(mem, uintptr(cr))

		alpha := uint32(t.ink.A)
		blend := alpha > 0 && alpha < 255 && !t.white && !t.gray && !t.outline
		var region pixRegion
		if blend {
			x0 := int(math.Floor(t.x)) - 2
			y0 := int(math.Floor(t.y)) - 2
			x1, y1 := w, h
			if t.wrap <= 0 {
				x1 = w
				y1 = int(math.Ceil(t.y+t.size*1.5)) + 6
			}
			region, blend = snapshotRegion(pix, w, h, x0, y0, x1, y1)
		}

		textPtr, _ := syscall.UTF16PtrFromString(t.text)
		drawAt := func(dx, dy int32) {
			var rc winRect
			flags := uint32(dtNoPrefix)
			if t.wrap > 0 {
				flags |= dtWordBreak
			} else {
				flags |= dtSingleLine
			}
			if t.white {
				rc.left = int32(math.Round(t.box.X)) + dx
				rc.top = int32(math.Round(t.box.Y)) + dy
				rc.right = int32(math.Round(t.box.X+t.box.W)) + dx
				rc.bottom = int32(math.Round(t.box.Y+t.box.H)) + dy
				flags |= dtCenter | dtVCenter
			} else {
				rc.left = int32(math.Round(t.x)) + dx
				rc.top = int32(math.Round(t.y)) + dy
				if t.wrap > 0 {
					rc.right = int32(math.Round(t.x+t.wrap)) + dx
				} else {
					rc.right = int32(w)
				}
				rc.bottom = int32(h)
			}
			procDrawTextW.Call(mem, uintptr(unsafe.Pointer(textPtr)), ^uintptr(0),
				uintptr(unsafe.Pointer(&rc)), uintptr(flags))
		}
		if t.outline {
			procSetTextColor.Call(mem, 0x00ffffff)
			for _, d := range [][2]int32{{-1, 0}, {1, 0}, {0, -1}, {0, 1},
				{-1, -1}, {1, -1}, {-1, 1}, {1, 1}} {
				drawAt(d[0], d[1])
			}
			procSetTextColor.Call(mem, uintptr(cr))
		}
		drawAt(0, 0)
		if blend {
			blendRegionAlpha(pix, w, region, alpha)
		}

		procSelectObject.Call(mem, oldFont)
		procDeleteObject.Call(font)
	}

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			o := (y*w + x) * 4
			i := img.PixOffset(x, y)
			img.Pix[i+0] = pix[o+2]
			img.Pix[i+1] = pix[o+1]
			img.Pix[i+2] = pix[o+0]
			img.Pix[i+3] = 255
		}
	}
}

type pixRegion struct {
	x0, y0, x1, y1 int
	before         []byte
}

func snapshotRegion(pix []byte, w, h, x0, y0, x1, y1 int) (pixRegion, bool) {
	x0 = max(0, min(x0, w))
	y0 = max(0, min(y0, h))
	x1 = max(0, min(x1, w))
	y1 = max(0, min(y1, h))
	if x1 <= x0 || y1 <= y0 {
		return pixRegion{}, false
	}
	row := (x1 - x0) * 4
	before := make([]byte, row*(y1-y0))
	for y := y0; y < y1; y++ {
		src := (y*w + x0) * 4
		dst := (y - y0) * row
		copy(before[dst:dst+row], pix[src:src+row])
	}
	return pixRegion{x0: x0, y0: y0, x1: x1, y1: y1, before: before}, true
}

// blendRegionAlpha re-mixes the pixels GDI changed with the colour behind
// them. The DIB starts as a copy of the image and text is drawn antialiased
// over it, so a pixel that changed is exactly foreground over background;
// scaling that delta by the ink alpha makes the export match the preview.
func blendRegionAlpha(pix []byte, w int, r pixRegion, alpha uint32) {
	row := (r.x1 - r.x0) * 4
	a := int(alpha)
	for y := r.y0; y < r.y1; y++ {
		dst := (y*w + r.x0) * 4
		src := (y - r.y0) * row
		for i := 0; i < row; i += 4 {
			for c := 0; c < 3; c++ {
				d := int(pix[dst+i+c])
				b := int(r.before[src+i+c])
				if d == b {
					continue
				}
				pix[dst+i+c] = byte((d*a + b*(255-a)) / 255)
			}
		}
	}
}
