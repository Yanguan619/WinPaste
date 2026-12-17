//go:build windows

// Package winframe repairs the window frame of mygo's frameless panel.
//
// mygo only answers WM_NCCALCSIZE when wParam is TRUE, the call that changes
// the window rect; other calls fall through to the default proc, which
// answers with the client area of an ordinary window. That answer can stick
// after a resize: the top border stays in the non-client area, so the panel
// is pushed down by its width and a blank strip shows above the content,
// until the non-client area is calculated again. A SetWindowPos with
// SWP_FRAMECHANGED forces that TRUE call, and mygo gives the top back to the
// client area once more.
package winframe

import (
	"syscall"
	"unsafe"
)

const (
	swpNoSize      = 0x0001
	swpNoMove      = 0x0002
	swpNoZOrder    = 0x0004
	swpNoActivate  = 0x0010
	swpFrameChange = 0x0020
)

var user32 = syscall.NewLazyDLL("user32.dll")

var (
	procSetWindowPos   = user32.NewProc("SetWindowPos")
	procGetWindowRect  = user32.NewProc("GetWindowRect")
	procClientToScreen = user32.NewProc("ClientToScreen")
)

type rect struct{ left, top, right, bottom int32 }

type point struct{ x, y int32 }

// ClientOffTop reports whether the client area starts below the window's top,
// the shape Windows leaves when it answers WM_NCCALCSIZE itself while a
// captionless window is resized: the top border stays in the non-client area,
// so the panel is pushed down by its width and a blank strip shows above it.
func ClientOffTop(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	var wr rect
	var p point
	if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr))); ok == 0 {
		return false
	}
	if ok, _, _ := procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&p))); ok == 0 {
		return false
	}
	// A hidden title bar keeps one pixel of it on Windows 11.
	return p.y-wr.top > 1
}

// Refresh makes Windows calculate the panel's non-client area again, which
// takes back the caption Windows may have added during a resize. It must run
// on the window's thread (mygo's main thread).
func Refresh(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0,
		uintptr(swpNoSize|swpNoMove|swpNoZOrder|swpNoActivate|swpFrameChange))
}
