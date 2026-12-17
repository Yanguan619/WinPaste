//go:build windows

package panel

import (
	"image"
	"log"
	"syscall"
	"time"
	"unsafe"

	"github.com/egoist/mygo/ui"
)

type rect struct{ left, top, right, bottom int32 }

type bitmapInfoHeader struct {
	size          uint32
	width         int32
	height        int32
	planes        uint16
	bitCount      uint16
	compression   uint32
	sizeImage     uint32
	xPelsPerMeter int32
	yPelsPerMeter int32
	clrUsed       uint32
	clrImportant  uint32
}

type bitmapInfo struct {
	header bitmapInfoHeader
	colors [3]uint32
}

var (
	backdropUser32 = syscall.NewLazyDLL("user32.dll")
	backdropGDI32  = syscall.NewLazyDLL("gdi32.dll")

	procGetWindowRect          = backdropUser32.NewProc("GetWindowRect")
	procGetDC                  = backdropUser32.NewProc("GetDC")
	procReleaseDC              = backdropUser32.NewProc("ReleaseDC")
	procCreateCompatibleDC     = backdropGDI32.NewProc("CreateCompatibleDC")
	procDeleteDC               = backdropGDI32.NewProc("DeleteDC")
	procCreateCompatibleBitmap = backdropGDI32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = backdropGDI32.NewProc("SelectObject")
	procBitBlt                 = backdropGDI32.NewProc("BitBlt")
	procGetDIBits              = backdropGDI32.NewProc("GetDIBits")
	procDeleteObject           = backdropGDI32.NewProc("DeleteObject")
	procSetThreadDpiContext    = backdropUser32.NewProc("SetThreadDpiAwarenessContext")
)

// dpiAwarenessPerMonitorV2 is DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2. The
// UI process may run DPI-unaware (mygo maps DIP window sizes itself), in which
// case GDI hands back virtualized coordinates: GetWindowRect would report the
// 352-DIP rectangle while the screen really holds 528 physical pixels there.
// Overriding the thread context for the duration of the grab keeps the capture
// pixel-aligned at 100%, 150% and mixed-DPI setups alike.
const dpiAwarenessPerMonitorV2 = ^uintptr(3) // (HANDLE)-4

// backdropOf grabs what is on screen under the panel's window rectangle and
// blurs it. It stands in for DWM's Mica/acrylic material, which mygo's
// transparent windows do not composite with a native view's page.
func backdropOf(hwnd uintptr) *ui.Bitmap {
	if hwnd == 0 {
		return nil
	}
	start := time.Now()
	prev, _, _ := procSetThreadDpiContext.Call(dpiAwarenessPerMonitorV2)
	if prev != 0 {
		defer procSetThreadDpiContext.Call(prev)
	}
	var r rect
	if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
		return nil
	}
	w, h := int(r.right-r.left), int(r.bottom-r.top)
	if w <= 0 || h <= 0 || w > 4096 || h > 4096 {
		return nil
	}

	screen, _, _ := procGetDC.Call(0)
	if screen == 0 {
		return nil
	}
	defer procReleaseDC.Call(0, screen)
	mem, _, _ := procCreateCompatibleDC.Call(screen)
	if mem == 0 {
		return nil
	}
	defer procDeleteDC.Call(mem)
	bitmap, _, _ := procCreateCompatibleBitmap.Call(screen, uintptr(w), uintptr(h))
	if bitmap == 0 {
		return nil
	}
	defer procDeleteObject.Call(bitmap)
	if old, _, _ := procSelectObject.Call(mem, bitmap); old != 0 {
		defer procSelectObject.Call(mem, old)
	}
	const (
		srcCopy    = 0x00CC0020
		captureBLT = 0x40000000
	)
	if ok, _, _ := procBitBlt.Call(mem, 0, 0, uintptr(w), uintptr(h),
		screen, uintptr(r.left), uintptr(r.top), srcCopy|captureBLT); ok == 0 {
		return nil
	}

	var info bitmapInfo
	info.header.size = uint32(unsafe.Sizeof(info.header))
	info.header.width = int32(w)
	info.header.height = -int32(h) // top-down rows
	info.header.planes = 1
	info.header.bitCount = 32
	info.header.compression = 0 // BI_RGB
	pixels := make([]byte, w*h*4)
	if ok, _, _ := procGetDIBits.Call(mem, bitmap, 0, uintptr(h),
		uintptr(unsafe.Pointer(&pixels[0])), uintptr(unsafe.Pointer(&info)), 0); ok == 0 {
		return nil
	}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		src := i * 4
		dst := img.PixOffset(i%w, i/w)
		img.Pix[dst+0] = pixels[src+2]
		img.Pix[dst+1] = pixels[src+1]
		img.Pix[dst+2] = pixels[src+0]
		img.Pix[dst+3] = 255
	}
	// The grab is in physical pixels, but the effect is a heavy blur: keeping
	// one sample per ~2 physical pixels cuts the blur and the bitmap upload
	// without any visible difference.
	if factor := (max(w, h) + 399) / 400; factor > 1 {
		img = downsample(img, factor)
		w, h = img.Bounds().Dx(), img.Bounds().Dy()
	}
	boxBlur(img, max(8, min(w, h)/24))
	soften(img, 0.35)
	blurred := time.Now()
	bmp := ui.NewBitmap(img)
	log.Printf("panel: backdrop %dx%d under %d,%d capture+blur %v bitmap %v",
		w, h, r.left, r.top, blurred.Sub(start), time.Since(blurred))
	return bmp
}

// downsample averages factor x factor blocks, so the blurred result stays
// smooth when mygo scales it back up to the window.
func downsample(img *image.RGBA, factor int) *image.RGBA {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	out := image.NewRGBA(image.Rect(0, 0, w/factor, h/factor))
	for y := 0; y < out.Bounds().Dy(); y++ {
		for x := 0; x < out.Bounds().Dx(); x++ {
			var sumR, sumG, sumB int
			for dy := 0; dy < factor; dy++ {
				for dx := 0; dx < factor; dx++ {
					p := img.PixOffset(x*factor+dx, y*factor+dy)
					sumR += int(img.Pix[p+0])
					sumG += int(img.Pix[p+1])
					sumB += int(img.Pix[p+2])
				}
			}
			n := factor * factor
			q := out.PixOffset(x, y)
			out.Pix[q+0] = uint8(sumR / n)
			out.Pix[q+1] = uint8(sumG / n)
			out.Pix[q+2] = uint8(sumB / n)
			out.Pix[q+3] = 255
		}
	}
	return out
}

// boxBlur blurs src in place with one horizontal and one vertical pass. Both
// passes use prefix sums: a naive window at radius 23 would read ~47 pixels per
// output pixel on a 528x570 grab (~28M samples), which is slow enough to show
// as a delay before the panel appears.
func boxBlur(img *image.RGBA, radius int) {
	if radius < 1 {
		return
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	tmp := make([]uint8, len(img.Pix))
	prefix := make([]int32, (max(w, h)+1)*3)
	blurLine := func(src, dst []uint8, n, stride int) {
		for i := 0; i < n; i++ {
			p := i * stride
			prefix[(i+1)*3+0] = prefix[i*3+0] + int32(src[p+0])
			prefix[(i+1)*3+1] = prefix[i*3+1] + int32(src[p+1])
			prefix[(i+1)*3+2] = prefix[i*3+2] + int32(src[p+2])
		}
		for i := 0; i < n; i++ {
			lo := max(0, i-radius)
			hi := min(n-1, i+radius)
			count := int32(hi - lo + 1)
			a := lo * 3
			b := (hi + 1) * 3
			p := i * stride
			dst[p+0] = uint8((prefix[b+0] - prefix[a+0]) / count)
			dst[p+1] = uint8((prefix[b+1] - prefix[a+1]) / count)
			dst[p+2] = uint8((prefix[b+2] - prefix[a+2]) / count)
			dst[p+3] = 255
		}
	}
	for y := 0; y < h; y++ {
		blurLine(img.Pix[y*img.Stride:], tmp[y*img.Stride:], w, 4)
	}
	for x := 0; x < w; x++ {
		blurLine(tmp[x*4:], img.Pix[x*4:], h, img.Stride)
	}
}

// soften pulls the blurred grab toward its own average colour. DWM's Mica
// blends the wallpaper at very low contrast before tinting; without this the
// wallpaper's gradient reads as grey-blue stripes in the gaps between cards.
func soften(img *image.RGBA, contrast float64) {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	var sumR, sumG, sumB float64
	n := float64(w * h)
	for i := 0; i < w*h; i++ {
		p := i * 4
		sumR += float64(img.Pix[p+0])
		sumG += float64(img.Pix[p+1])
		sumB += float64(img.Pix[p+2])
	}
	mr, mg, mb := sumR/n, sumG/n, sumB/n
	mix := func(v uint8, mean float64) uint8 {
		x := mean + (float64(v)-mean)*contrast
		if x < 0 {
			x = 0
		} else if x > 255 {
			x = 255
		}
		return uint8(x + 0.5)
	}
	for i := 0; i < w*h; i++ {
		p := i * 4
		img.Pix[p+0] = mix(img.Pix[p+0], mr)
		img.Pix[p+1] = mix(img.Pix[p+1], mg)
		img.Pix[p+2] = mix(img.Pix[p+2], mb)
	}
}
