//go:build windows && !noscreencapture

package shot

import (
	"fmt"
	"image"
	"syscall"
	"time"
	"unsafe"
)

var (
	clipUser32 = syscall.NewLazyDLL("user32.dll")
	clipKernel = syscall.NewLazyDLL("kernel32.dll")

	procOpenClipboard    = clipUser32.NewProc("OpenClipboard")
	procCloseClipboard   = clipUser32.NewProc("CloseClipboard")
	procEmptyClipboard   = clipUser32.NewProc("EmptyClipboard")
	procSetClipboardData = clipUser32.NewProc("SetClipboardData")
	procGlobalAlloc      = clipKernel.NewProc("GlobalAlloc")
	procGlobalLock       = clipKernel.NewProc("GlobalLock")
	procGlobalUnlock     = clipKernel.NewProc("GlobalUnlock")
	procGlobalFree       = clipKernel.NewProc("GlobalFree")
	procKeybdEvent       = clipUser32.NewProc("keybd_event")
	procSetCursorPos     = clipUser32.NewProc("SetCursorPos")
)

const (
	cfDIB         = 8
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
)

// writeImageToClipboard puts img on the clipboard as CF_DIB, the format the
// engine's clipboard monitor decodes and stores in the history.
func writeImageToClipboard(img *image.RGBA) error {
	if img == nil || img.Bounds().Empty() {
		return fmt.Errorf("empty image")
	}
	return setClipboardBytes(cfDIB, dibBytes(img), "")
}

// setClipboardBytes hands raw to the clipboard as format. The clipboard owns
// the global block on success; every failure frees it.
func setClipboardBytes(format uint32, raw []byte, kind string) error {
	var opened bool
	for i := 0; i < 8; i++ {
		if ok, _, _ := procOpenClipboard.Call(0); ok != 0 {
			opened = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !opened {
		return fmt.Errorf("OpenClipboard failed")
	}
	defer procCloseClipboard.Call()
	if ok, _, err := procEmptyClipboard.Call(); ok == 0 {
		return fmt.Errorf("EmptyClipboard: %v", err)
	}

	mem, _, err := procGlobalAlloc.Call(gmemMoveable, uintptr(len(raw)))
	if mem == 0 {
		return fmt.Errorf("GlobalAlloc: %v", err)
	}
	ptr, _, err := procGlobalLock.Call(mem)
	if ptr == 0 {
		procGlobalFree.Call(mem)
		return fmt.Errorf("GlobalLock: %v", err)
	}
	copy(unsafe.Slice((*byte)(win32Pointer(ptr)), len(raw)), raw)
	procGlobalUnlock.Call(mem)

	if ok, _, err := procSetClipboardData.Call(uintptr(format), mem); ok == 0 {
		procGlobalFree.Call(mem)
		if kind != "" {
			return fmt.Errorf("SetClipboardData %s: %v", kind, err)
		}
		return fmt.Errorf("SetClipboardData: %v", err)
	}
	// The clipboard owns the block from here on.
	return nil
}

// writeTextToClipboard puts plain text on the clipboard (CF_UNICODETEXT).
func writeTextToClipboard(text string) error {
	raw, err := syscall.UTF16FromString(text)
	if err != nil {
		return err
	}
	bytes := unsafe.Slice((*byte)(unsafe.Pointer(&raw[0])), len(raw)*2)
	return setClipboardBytes(cfUnicodeText, bytes, "text")
}

// win32Pointer converts a pointer-sized value returned by a Win32 syscall
// back into a pointer. Keep the conversion here: go vet cannot see provenance
// across syscall returns and otherwise flags every call site.
func win32Pointer(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}

// sendCtrlV injects Ctrl+V after the overlay closed and focus returned.
func sendCtrlV() {
	const (
		vkControl = 0x11
		vkV       = 0x56
		keyUp     = 0x0002
	)
	procKeybdEvent.Call(vkControl, 0, 0, 0)
	procKeybdEvent.Call(vkV, 0, 0, 0)
	time.Sleep(20 * time.Millisecond)
	procKeybdEvent.Call(vkV, 0, keyUp, 0)
	procKeybdEvent.Call(vkControl, 0, keyUp, 0)
}

// moveSystemCursor nudges the real pointer; WASD pixel walking uses it.
func moveSystemCursor(dx, dy int) {
	var p struct{ x, y int32 }
	if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&p))); ok == 0 {
		return
	}
	procSetCursorPos.Call(uintptr(int(p.x)+dx), uintptr(int(p.y)+dy))
}
