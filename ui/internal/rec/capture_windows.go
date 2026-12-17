//go:build windows && !noscreencapture

package rec

import (
	"image"
	"sync"
	"syscall"
	"unsafe"
)

// WDA_EXCLUDEFROMCAPTURE: the bar stays out of screenshots and recordings.
const wdaExcludeFromCapture = 0x11

type osVersionInfo struct {
	size     uint32
	major    uint32
	minor    uint32
	build    uint32
	platform uint32
	csd      [128]uint16
}

var buildOnce = sync.OnceValue(func() uint32 {
	proc := syscall.NewLazyDLL("ntdll.dll").NewProc("RtlGetVersion")
	v := osVersionInfo{size: uint32(unsafe.Sizeof(osVersionInfo{}))}
	if ret, _, _ := proc.Call(uintptr(unsafe.Pointer(&v))); ret == 0 {
		return v.build
	}
	return 0
})

func excludeFromCapture(hwnd uintptr) {
	// WDA_EXCLUDEFROMCAPTURE is only reliable from Windows 10 2004; older
	// systems would turn the whole bar black, so leave it visible there.
	if hwnd == 0 || buildOnce() < 19041 {
		return
	}
	proc := syscall.NewLazyDLL("user32.dll").NewProc("SetWindowDisplayAffinity")
	_, _, _ = proc.Call(hwnd, wdaExcludeFromCapture)
}

const (
	dpiAwarenessPerMonitorV2 = ^uintptr(3)
	swpNoZOrder              = 0x0004
	swpNoActivate            = 0x0010
)

type winRect struct {
	left, top, right, bottom int32
}

type monitorInfo struct {
	cbSize    uint32
	rcMonitor winRect
	rcWork    winRect
	dwFlags   uint32
}

var (
	procUser32           = syscall.NewLazyDLL("user32.dll")
	procSetThreadDPI     = procUser32.NewProc("SetThreadDpiAwarenessContext")
	procGetWindowRect    = procUser32.NewProc("GetWindowRect")
	procSetWindowPos     = procUser32.NewProc("SetWindowPos")
	procMonitorFromPoint = procUser32.NewProc("MonitorFromPoint")
	procGetMonitorInfo   = procUser32.NewProc("GetMonitorInfoW")
)

// setWindowPhysical pins a mygo window to an exact physical-pixel rectangle.
// WindowOptions sizes are rendered through the thread's DPI context, so the
// overlay would otherwise shrink on a 150%/200% monitor.
func setWindowPhysical(hwnd uintptr, r image.Rectangle) {
	if hwnd == 0 {
		return
	}
	prev, _, _ := procSetThreadDPI.Call(dpiAwarenessPerMonitorV2)
	if prev != 0 {
		defer procSetThreadDPI.Call(prev)
	}
	procSetWindowPos.Call(hwnd, 0,
		uintptr(int32(r.Min.X)), uintptr(int32(r.Min.Y)),
		uintptr(int32(r.Dx())), uintptr(int32(r.Dy())),
		swpNoZOrder|swpNoActivate)
}

// workAreaAt returns the monitor work area (physical pixels) containing pt.
func workAreaAt(pt image.Point) image.Rectangle {
	prev, _, _ := procSetThreadDPI.Call(dpiAwarenessPerMonitorV2)
	if prev != 0 {
		defer procSetThreadDPI.Call(prev)
	}
	mon, _, _ := procMonitorFromPoint.Call(
		uintptr(uint32(pt.X))|uintptr(uint32(pt.Y))<<32, 2 /* MONITOR_DEFAULTTONEAREST */)
	if mon == 0 {
		return image.Rectangle{}
	}
	mi := monitorInfo{cbSize: uint32(unsafe.Sizeof(monitorInfo{}))}
	if ok, _, _ := procGetMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&mi))); ok == 0 {
		return image.Rectangle{}
	}
	return image.Rect(int(mi.rcWork.left), int(mi.rcWork.top),
		int(mi.rcWork.right), int(mi.rcWork.bottom))
}
