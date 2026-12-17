//go:build windows && !noscreencapture

package shot

import (
	"image"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	shotDwmapi = syscall.NewLazyDLL("dwmapi.dll")
	shotKernel = syscall.NewLazyDLL("kernel32.dll")
	shotShcore = syscall.NewLazyDLL("shcore.dll")

	procGetTopWindow       = shotUser32.NewProc("GetTopWindow")
	procGetWindow          = shotUser32.NewProc("GetWindow")
	procIsWindowVisible    = shotUser32.NewProc("IsWindowVisible")
	procIsIconic           = shotUser32.NewProc("IsIconic")
	procGetWindowRect      = shotUser32.NewProc("GetWindowRect")
	procGetWindowTextW     = shotUser32.NewProc("GetWindowTextW")
	procGetClassNameW      = shotUser32.NewProc("GetClassNameW")
	procGetWindowThreadPID = shotUser32.NewProc("GetWindowThreadProcessId")
	procGetAsyncKeyState   = shotUser32.NewProc("GetAsyncKeyState")
	procGetWindowLongPtrW  = shotUser32.NewProc("GetWindowLongPtrW")
	procGetDpiForWindow    = shotUser32.NewProc("GetDpiForWindow")
	procDwmGetWindowAttr   = shotDwmapi.NewProc("DwmGetWindowAttribute")
	procOpenProcess        = shotKernel.NewProc("OpenProcess")
	procQueryFullProcess   = shotKernel.NewProc("QueryFullProcessImageNameW")
	procCloseHandle        = shotKernel.NewProc("CloseHandle")
	procGetDpiForMonitor   = shotShcore.NewProc("GetDpiForMonitor")
)

// windowScale is the DPI scale of the window's monitor (1.0 at 96 DPI).
func windowScale(hwnd uintptr) float64 {
	if hwnd == 0 {
		return 1
	}
	dpi, _, _ := procGetDpiForWindow.Call(hwnd)
	if dpi == 0 {
		return 1
	}
	return float64(dpi) / 96
}

// monitorScale is the DPI scale of the monitor containing pt. Pins need it
// before their window exists, so the shadow margin is reserved at the right
// physical size from the first frame.
func monitorScale(pt image.Point) float64 {
	const (
		monitorDefaultToNearest = 2
		mdtEffectiveDPI         = 0
	)
	mon, _, _ := procMonitorFromPoint.Call(
		uintptr(uint32(pt.X))|uintptr(uint32(pt.Y))<<32, monitorDefaultToNearest)
	if mon == 0 {
		return 1
	}
	var dpiX, dpiY uint32
	hr, _, _ := procGetDpiForMonitor.Call(mon, mdtEffectiveDPI,
		uintptr(unsafe.Pointer(&dpiX)), uintptr(unsafe.Pointer(&dpiY)))
	if hr != 0 || dpiX == 0 {
		return 1
	}
	return float64(dpiX) / 96
}

const (
	gwHwndNext               = 2
	gwChild                  = 5
	dwmwaExtendedFrameBounds = 9
	dwmwaCloaked             = 14
	gwlExStyle               = 0xFFFFFFEC
	wsExToolWindow           = 0x00000080
	processQueryLimitedInfo  = 0x1000
)

type procInfo struct {
	app  string
	path string
	at   time.Time
}

var procCache = struct {
	sync.Mutex
	m map[uint32]procInfo
}{m: map[uint32]procInfo{}}

// processInfo resolves and caches a PID's executable name. The overlay hit
// tests on every mouse move, so OpenProcess must not run on the hot path.
func processInfo(pid uint32) (app, path string) {
	if pid == 0 {
		return "", ""
	}
	procCache.Lock()
	if v, ok := procCache.m[pid]; ok && time.Since(v.at) < time.Minute {
		procCache.Unlock()
		return v.app, v.path
	}
	procCache.Unlock()

	h, _, _ := procOpenProcess.Call(processQueryLimitedInfo, 0, uintptr(pid))
	if h != 0 {
		defer procCloseHandle.Call(h)
		var buf [520]uint16
		n := uint32(len(buf))
		if ok, _, _ := procQueryFullProcess.Call(h, 0,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n))); ok != 0 && n > 0 {
			path = syscall.UTF16ToString(buf[:n])
		}
	}
	if path != "" {
		base := filepath.Base(path)
		app = strings.TrimSuffix(base, filepath.Ext(base))
	}
	procCache.Lock()
	procCache.m[pid] = procInfo{app: app, path: path, at: time.Now()}
	procCache.Unlock()
	return app, path
}

// enumerateSnapTargets lists visible windows and their direct child elements
// on the captured monitor, excluding this process (the overlay itself). It
// walks the window list with GetTopWindow/GetWindow instead of EnumWindows so
// no process-lifetime callbacks are allocated per screenshot.
func enumerateSnapTargets(monitor image.Rectangle, dipW, dipH float32, ownPID uint32) []snapTarget {
	scale := 1.0
	if dipW > 0 {
		scale = float64(monitor.Dx()) / float64(dipW)
	}
	var targets []snapTarget
	add := func(hwnd uintptr, element bool, parent uintptr, z int) {
		if hwnd == 0 {
			return
		}
		if ok, _, _ := procIsWindowVisible.Call(hwnd); ok == 0 {
			return
		}
		if ok, _, _ := procIsIconic.Call(hwnd); ok != 0 {
			return
		}
		var pid uint32
		procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		if pid == ownPID {
			return
		}
		exStyle, _, _ := procGetWindowLongPtrW.Call(hwnd, uintptr(gwlExStyle))
		if !element && exStyle&wsExToolWindow != 0 {
			return
		}
		var cloaked uint32
		if hr, _, _ := procDwmGetWindowAttr.Call(hwnd, dwmwaCloaked,
			uintptr(unsafe.Pointer(&cloaked)), unsafe.Sizeof(cloaked)); hr == 0 && cloaked != 0 {
			return
		}
		var r winRect
		got := false
		if hr, _, _ := procDwmGetWindowAttr.Call(hwnd, dwmwaExtendedFrameBounds,
			uintptr(unsafe.Pointer(&r)), unsafe.Sizeof(r)); hr == 0 {
			got = true
		}
		if !got {
			if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
				return
			}
		}
		phys := image.Rect(int(r.left), int(r.top), int(r.right), int(r.bottom))
		phys = phys.Intersect(monitor)
		if phys.Dx() < 24 || phys.Dy() < 24 {
			return
		}
		class := windowString(procGetClassNameW, hwnd)
		switch class {
		case "Progman", "WorkerW", "Shell_TrayWnd", "Shell_SecondaryTrayWnd",
			"Windows.UI.Composition.DesktopWindowContentBridge":
			return
		}
		title := windowString(procGetWindowTextW, hwnd)
		app, exe := processInfo(pid)
		if !element && title == "" && app == "" {
			return
		}
		label := title
		if element && label == "" {
			label = class
		}
		targets = append(targets, snapTarget{
			HWND:    hwnd,
			Parent:  parent,
			PID:     pid,
			Z:       z,
			AppName: app,
			ExePath: exe,
			Class:   class,
			Rect:    physToDip(phys, monitor, scale),
			Phys:    phys,
			Title:   label,
			Element: element,
		})
	}

	top, _, _ := procGetTopWindow.Call(0)
	z := 0
	for top != 0 {
		before := len(targets)
		add(top, false, 0, z)
		if len(targets) > before {
			child, _, _ := procGetWindow.Call(top, gwChild)
			for child != 0 {
				add(child, true, top, z)
				next, _, _ := procGetWindow.Call(child, gwHwndNext)
				child = next
				if len(targets) > 400 {
					break
				}
			}
		}
		next, _, _ := procGetWindow.Call(top, gwHwndNext)
		top = next
		z++
		if len(targets) > 800 {
			break
		}
	}
	out := sortSnapTargets(targets)
	for i := range out {
		out[i].Rect = clampRect(out[i].Rect, float64(dipW), float64(dipH))
	}
	return out
}

func windowString(proc *syscall.LazyProc, hwnd uintptr) string {
	var buf [256]uint16
	n, _, _ := proc.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

const vkMenu = 0x12

func altHeld() bool {
	state, _, _ := procGetAsyncKeyState.Call(vkMenu)
	return state&0x8000 != 0
}
