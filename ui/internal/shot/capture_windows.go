//go:build windows && !noscreencapture

package shot

import (
	"fmt"
	"image"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

type winRect struct{ left, top, right, bottom int32 }

type winPoint struct{ x, y int32 }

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

type monitorInfo struct {
	size    uint32
	monitor winRect
	work    winRect
	flags   uint32
}

type cursorInfo struct {
	size   uint32
	flags  uint32
	cursor uintptr
	pos    winPoint
}

type iconInfo struct {
	icon  int32
	xHot  int32
	yHot  int32
	mask  uintptr
	color uintptr
}

const (
	monitorDefaultToNearest  = 2
	dpiAwarenessPerMonitorV2 = ^uintptr(3)
	cursorShowing            = 0x00000001
	diNormal                 = 0x00000003
)

var (
	shotUser32 = syscall.NewLazyDLL("user32.dll")
	shotGDI32  = syscall.NewLazyDLL("gdi32.dll")

	procGetCursorPos       = shotUser32.NewProc("GetCursorPos")
	procMonitorFromPoint   = shotUser32.NewProc("MonitorFromPoint")
	procGetMonitorInfoW    = shotUser32.NewProc("GetMonitorInfoW")
	procGetDC              = shotUser32.NewProc("GetDC")
	procReleaseDC          = shotUser32.NewProc("ReleaseDC")
	procSetThreadDPI       = shotUser32.NewProc("SetThreadDpiAwarenessContext")
	procSetWindowPos       = shotUser32.NewProc("SetWindowPos")
	procGetCursorInfo      = shotUser32.NewProc("GetCursorInfo")
	procGetIconInfo        = shotUser32.NewProc("GetIconInfo")
	procDrawIconEx         = shotUser32.NewProc("DrawIconEx")
	procCreateCompatibleDC = shotGDI32.NewProc("CreateCompatibleDC")
	procDeleteDC           = shotGDI32.NewProc("DeleteDC")
	procCreateDIBSection   = shotGDI32.NewProc("CreateDIBSection")
	procSelectObject       = shotGDI32.NewProc("SelectObject")
	procBitBlt             = shotGDI32.NewProc("BitBlt")
	procDeleteObject       = shotGDI32.NewProc("DeleteObject")
	procGetSystemMetrics   = shotUser32.NewProc("GetSystemMetrics")
	procScreenToClient     = shotUser32.NewProc("ScreenToClient")
	procChildFromPoint     = shotUser32.NewProc("ChildWindowFromPointEx")
	procPostMessageW       = shotUser32.NewProc("PostMessageW")
	procPrintWindow        = shotUser32.NewProc("PrintWindow")
	procGetWindowDC        = shotUser32.NewProc("GetWindowDC")
)

const (
	wmMouseWheel        = 0x020A
	cwpSkipInvisible    = 1
	cwpSkipDisabled     = 2
	cwpSkipTransparent  = 4
	pwRenderFullContent = 2
)

// forwardWheel posts one wheel notch to the window under the cursor so long
// screenshot keeps the native scroll feel instead of scrolling our overlay.
func forwardWheel(hwnd uintptr, x, y int32, down bool) bool {
	if hwnd == 0 {
		return false
	}
	pt := winPoint{x: x, y: y}
	procScreenToClient.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
	child, _, _ := procChildFromPoint.Call(hwnd, uintptr(unsafe.Pointer(&pt)),
		cwpSkipInvisible|cwpSkipDisabled|cwpSkipTransparent)
	target := hwnd
	if child != 0 {
		target = child
	}
	delta := int32(120)
	if down {
		delta = -120
	}
	wparam := uintptr(uint32(delta) << 16)
	lparam := uintptr(uint16(int16(x))) | uintptr(uint16(int16(y)))<<16
	ok, _, _ := procPostMessageW.Call(target, wmMouseWheel, wparam, lparam)
	return ok != 0
}

// captureCursor toggles whether the pointer is baked into a new frame
// (setting app.shot_cursor).
var captureCursor atomic.Bool

func init() { captureCursor.Store(true) }

type screenShot struct {
	img    *image.RGBA
	phys   image.Rectangle
	cursor image.Point
}

// frame is one top-down BGRA image of a screen rectangle.
type frame struct {
	w, h int
	pix  []byte
}

// grabber keeps one screen DC, memory DC and top-down DIB section alive. The
// old code recreated all three (and copied through GetDIBits) for every frame,
// which capped capture at roughly 20 ms per 1080p frame. Here BitBlt writes
// straight into the DIB's pixels, so a frame is one blit plus a cursor draw.
type grabber struct {
	mu     sync.Mutex
	screen uintptr
	mem    uintptr
	bitmap uintptr
	old    uintptr
	bits   unsafe.Pointer
	pix    []byte
	w, h   int
}

var sharedGrabber grabber

func (g *grabber) ensure(w, h int) error {
	if g.mem != 0 && g.w == w && g.h == h {
		return nil
	}
	g.release()

	screen, _, err := procGetDC.Call(0)
	if screen == 0 {
		return fmt.Errorf("GetDC: %v", err)
	}
	mem, _, err := procCreateCompatibleDC.Call(screen)
	if mem == 0 {
		procReleaseDC.Call(0, screen)
		return fmt.Errorf("CreateCompatibleDC: %v", err)
	}

	var info bitmapInfo
	info.header.size = uint32(unsafe.Sizeof(info.header))
	info.header.width = int32(w)
	info.header.height = -int32(h)
	info.header.planes = 1
	info.header.bitCount = 32
	info.header.compression = 0
	info.header.sizeImage = uint32(w * h * 4)

	var bits unsafe.Pointer
	bitmap, _, err := procCreateDIBSection.Call(
		screen,
		uintptr(unsafe.Pointer(&info)),
		0, // DIB_RGB_COLORS
		uintptr(unsafe.Pointer(&bits)),
		0,
		0,
	)
	if bitmap == 0 || bits == nil {
		procDeleteDC.Call(mem)
		procReleaseDC.Call(0, screen)
		return fmt.Errorf("CreateDIBSection: %v", err)
	}
	old, _, _ := procSelectObject.Call(mem, bitmap)
	g.screen = screen
	g.mem = mem
	g.bitmap = bitmap
	g.old = old
	g.bits = bits
	g.pix = unsafe.Slice((*byte)(bits), w*h*4)
	g.w, g.h = w, h
	return nil
}

func (g *grabber) release() {
	if g.mem != 0 {
		if g.old != 0 {
			procSelectObject.Call(g.mem, g.old)
		}
		procDeleteDC.Call(g.mem)
	}
	if g.bitmap != 0 {
		procDeleteObject.Call(g.bitmap)
	}
	if g.screen != 0 {
		procReleaseDC.Call(0, g.screen)
	}
	g.screen, g.mem, g.bitmap, g.old = 0, 0, 0, 0
	g.bits = nil
	g.pix = nil
	g.w, g.h = 0, 0
}

func (g *grabber) grab(r image.Rectangle) (*frame, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	w, h := r.Dx(), r.Dy()
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
		return nil, fmt.Errorf("bad capture size %dx%d", w, h)
	}
	if err := g.ensure(w, h); err != nil {
		return nil, err
	}

	const (
		srcCopy    = 0x00CC0020
		captureBLT = 0x40000000
	)
	ok, _, err := procBitBlt.Call(g.mem, 0, 0, uintptr(w), uintptr(h),
		g.screen, uintptr(int32(r.Min.X)), uintptr(int32(r.Min.Y)), srcCopy|captureBLT)
	if ok == 0 {
		// A display topology change can invalidate the cached DC/bitmap;
		// rebuild once before giving up.
		g.release()
		if err := g.ensure(w, h); err != nil {
			return nil, err
		}
		ok, _, err = procBitBlt.Call(g.mem, 0, 0, uintptr(w), uintptr(h),
			g.screen, uintptr(int32(r.Min.X)), uintptr(int32(r.Min.Y)), srcCopy|captureBLT)
		if ok == 0 {
			return nil, fmt.Errorf("BitBlt: %v", err)
		}
	}

	drawCursor(g.mem, r, w, h)
	return &frame{w: w, h: h, pix: g.pix}, nil
}

// drawCursor paints the real system cursor into the captured frame. BitBlt
// does not include it, so recordings used to have no pointer at all.
func drawCursor(dc uintptr, r image.Rectangle, w, h int) {
	if !captureCursor.Load() {
		return
	}
	var ci cursorInfo
	ci.size = uint32(unsafe.Sizeof(ci))
	if ok, _, _ := procGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); ok == 0 {
		return
	}
	if ci.flags&cursorShowing == 0 || ci.cursor == 0 {
		return
	}
	x := int(ci.pos.x) - r.Min.X
	y := int(ci.pos.y) - r.Min.Y

	var ii iconInfo
	if ok, _, _ := procGetIconInfo.Call(ci.cursor, uintptr(unsafe.Pointer(&ii))); ok != 0 {
		x -= int(ii.xHot)
		y -= int(ii.yHot)
		if ii.mask != 0 {
			procDeleteObject.Call(ii.mask)
		}
		if ii.color != 0 {
			procDeleteObject.Call(ii.color)
		}
	}
	if x <= -64 || y <= -64 || x >= w+64 || y >= h+64 {
		return
	}
	procDrawIconEx.Call(dc, uintptr(int32(x)), uintptr(int32(y)), ci.cursor, 0, 0, 0, 0, diNormal)
}

func shotFromFrame(f *frame, phys image.Rectangle, cursor image.Point) *screenShot {
	img := image.NewRGBA(image.Rect(0, 0, f.w, f.h))
	for i := 0; i < f.w*f.h; i++ {
		src := i * 4
		img.Pix[src+0] = f.pix[src+2]
		img.Pix[src+1] = f.pix[src+1]
		img.Pix[src+2] = f.pix[src+0]
		img.Pix[src+3] = 255
	}
	return &screenShot{img: img, phys: phys, cursor: cursor}
}

// captureMonitor grabs the monitor under the cursor in physical pixels. The
// thread is switched to per-monitor DPI for the call so GDI is not handed
// virtualized coordinates; the UI process itself may be DPI-unaware.
func captureMonitor() (*screenShot, error) {
	prev, _, _ := procSetThreadDPI.Call(dpiAwarenessPerMonitorV2)
	if prev != 0 {
		defer procSetThreadDPI.Call(prev)
	}

	var cur winPoint
	if ok, _, err := procGetCursorPos.Call(uintptr(unsafe.Pointer(&cur))); ok == 0 {
		return nil, fmt.Errorf("GetCursorPos: %v", err)
	}
	mon, _, _ := procMonitorFromPoint.Call(
		uintptr(uint32(cur.x))|uintptr(uint32(cur.y))<<32, monitorDefaultToNearest)
	if mon == 0 {
		return nil, fmt.Errorf("MonitorFromPoint failed")
	}
	var mi monitorInfo
	mi.size = uint32(unsafe.Sizeof(mi))
	if ok, _, err := procGetMonitorInfoW.Call(mon, uintptr(unsafe.Pointer(&mi))); ok == 0 {
		return nil, fmt.Errorf("GetMonitorInfo: %v", err)
	}

	r := mi.monitor
	w, h := int(r.right-r.left), int(r.bottom-r.top)
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
		return nil, fmt.Errorf("bad monitor size %dx%d", w, h)
	}

	f, err := grabBGRA(image.Rect(int(r.left), int(r.top), int(r.right), int(r.bottom)))
	if err != nil {
		return nil, err
	}
	return shotFromFrame(f,
		image.Rect(int(r.left), int(r.top), int(r.right), int(r.bottom)),
		image.Pt(int(cur.x), int(cur.y))), nil
}

// captureVirtualScreen grabs all monitors as one physical image. The overlay
// spans the virtual desktop, including negative coordinates.
func captureVirtualScreen() (*screenShot, error) {
	prev, _, _ := procSetThreadDPI.Call(dpiAwarenessPerMonitorV2)
	if prev != 0 {
		defer procSetThreadDPI.Call(prev)
	}
	const (
		smXVirtualScreen  = 76
		smYVirtualScreen  = 77
		smCXVirtualScreen = 78
		smCYVirtualScreen = 79
	)
	get := func(i int) int {
		v, _, _ := procGetSystemMetrics.Call(uintptr(i))
		return int(int32(v))
	}
	x, y := get(smXVirtualScreen), get(smYVirtualScreen)
	w, h := get(smCXVirtualScreen), get(smCYVirtualScreen)
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("bad virtual screen %dx%d", w, h)
	}
	phys := image.Rect(x, y, x+w, y+h)
	f, err := grabBGRA(phys)
	if err != nil {
		return nil, err
	}
	cur, _ := CursorPos()
	return shotFromFrame(f, phys, cur), nil
}

// grabBGRA BitBlts r (physical screen pixels) into a top-down BGRA buffer.
func grabBGRA(r image.Rectangle) (*frame, error) {
	prev, _, _ := procSetThreadDPI.Call(dpiAwarenessPerMonitorV2)
	if prev != 0 {
		defer procSetThreadDPI.Call(prev)
	}
	return sharedGrabber.grab(r)
}

// CaptureBGRA grabs a physical screen rectangle as top-down BGRA rows. The
// returned slice is reused by the next call; callers must consume or copy it
// before grabbing again.
func CaptureBGRA(r image.Rectangle) ([]byte, int, int, error) {
	f, err := grabBGRA(r)
	if err != nil {
		return nil, 0, 0, err
	}
	return f.pix, f.w, f.h, nil
}

// CursorPos returns the system cursor in physical screen pixels.
func CursorPos() (image.Point, error) {
	prev, _, _ := procSetThreadDPI.Call(dpiAwarenessPerMonitorV2)
	if prev != 0 {
		defer procSetThreadDPI.Call(prev)
	}
	var p winPoint
	if ok, _, err := procGetCursorPos.Call(uintptr(unsafe.Pointer(&p))); ok == 0 {
		return image.Point{}, fmt.Errorf("GetCursorPos: %v", err)
	}
	return image.Pt(int(p.x), int(p.y)), nil
}

// setWindowPhysical places a frameless window at exact physical pixels. Using
// SetWindowPos avoids converting the monitor rect into mygo's DIP space.
func setWindowPhysical(hwnd uintptr, r image.Rectangle) {
	if hwnd == 0 {
		return
	}
	const (
		swpNoZOrder   = 0x0004
		swpNoActivate = 0x0010
	)
	procSetWindowPos.Call(hwnd, 0,
		uintptr(int32(r.Min.X)), uintptr(int32(r.Min.Y)),
		uintptr(int32(r.Dx())), uintptr(int32(r.Dy())),
		swpNoZOrder|swpNoActivate)
}

// windowPhysical returns a window's outer frame in physical screen pixels.
// It is the rectangle PrintWindow captures, so live pins stay aligned.
func windowPhysical(hwnd uintptr) image.Rectangle {
	if hwnd == 0 {
		return image.Rectangle{}
	}
	prev, _, _ := procSetThreadDPI.Call(dpiAwarenessPerMonitorV2)
	if prev != 0 {
		defer procSetThreadDPI.Call(prev)
	}
	var r winRect
	if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
		return image.Rectangle{}
	}
	return image.Rect(int(r.left), int(r.top), int(r.right), int(r.bottom))
}

// captureWindowImage renders one window, including non-client chrome, through
// PrintWindow; if that fails (some hardware overlays) it falls back to a
// window-DC blit. The result is a standalone RGBA image.
func captureWindowImage(hwnd uintptr) *image.RGBA {
	r := windowPhysical(hwnd)
	if r.Empty() || r.Dx() > 16384 || r.Dy() > 16384 {
		return nil
	}
	w, h := r.Dx(), r.Dy()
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

	var info bitmapInfo
	info.header.size = uint32(unsafe.Sizeof(info.header))
	info.header.width = int32(w)
	info.header.height = -int32(h)
	info.header.planes = 1
	info.header.bitCount = 32
	info.header.sizeImage = uint32(w * h * 4)
	var bits unsafe.Pointer
	bitmap, _, _ := procCreateDIBSection.Call(screen,
		uintptr(unsafe.Pointer(&info)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == nil {
		return nil
	}
	defer procDeleteObject.Call(bitmap)
	old, _, _ := procSelectObject.Call(mem, bitmap)
	defer procSelectObject.Call(mem, old)

	ok, _, _ := procPrintWindow.Call(hwnd, mem, pwRenderFullContent)
	if ok == 0 {
		wdc, _, _ := procGetWindowDC.Call(hwnd)
		if wdc == 0 {
			return nil
		}
		const srccopy = 0x00CC0020
		procBitBlt.Call(mem, 0, 0, uintptr(w), uintptr(h), wdc, 0, 0, srccopy)
		procReleaseDC.Call(hwnd, wdc)
	}

	pix := unsafe.Slice((*byte)(bits), w*h*4)
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			s := (y*w + x) * 4
			i := out.PixOffset(x, y)
			out.Pix[i+0] = pix[s+2]
			out.Pix[i+1] = pix[s+1]
			out.Pix[i+2] = pix[s+0]
			out.Pix[i+3] = 255
		}
	}
	return out
}
