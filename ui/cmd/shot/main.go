// Command shot captures a window of this desktop to a PNG, so the panel can be
// checked without a human looking at the screen.
//
//	go run ./cmd/shot -class MyGoWindow -out panel.png
//	go run ./cmd/shot -pid 1234 -out panel.png
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")

	procEnumWindows       = user32.NewProc("EnumWindows")
	procSetDpiAwareness   = user32.NewProc("SetProcessDpiAwarenessContext")
	procGetWindowRect     = user32.NewProc("GetWindowRect")
	procIsWindowVisible   = user32.NewProc("IsWindowVisible")
	procGetWindowThreadID = user32.NewProc("GetWindowThreadProcessId")
	procGetClassNameW     = user32.NewProc("GetClassNameW")
	procGetWindowTextW    = user32.NewProc("GetWindowTextW")
	procGetDC             = user32.NewProc("GetDC")
	procReleaseDC         = user32.NewProc("ReleaseDC")

	procCreateCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = gdi32.NewProc("SelectObject")
	procBitBlt                 = gdi32.NewProc("BitBlt")
	procPrintWindow            = user32.NewProc("PrintWindow")
	procGetDIBits              = gdi32.NewProc("GetDIBits")
	procDeleteObject           = gdi32.NewProc("DeleteObject")
	procDeleteDC               = gdi32.NewProc("DeleteDC")
)

type rect struct{ Left, Top, Right, Bottom int32 }

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

func main() {
	// 截图必须按物理像素抓，否则 150% DPI 下 GetWindowRect 和 PrintWindow
	// 都被系统按 96 DPI 虚拟化，读到的尺寸和实际渲染对不上。
	procSetDpiAwareness.Call(^uintptr(0) - 3) // PER_MONITOR_AWARE_V2 (-4)
	class := flag.String("class", "", "window class name (e.g. MyGoWindow)")
	pid := flag.Uint("pid", 0, "process id owning the window")
	title := flag.String("title", "", "window title (exact)")
	out := flag.String("out", "shot.png", "output png")
	flag.Parse()

	hwnd, err := findWindow(*class, uint32(*pid), *title)
	if err != nil {
		log.Fatal(err)
	}
	img, err := capture(hwnd)
	if err != nil {
		log.Fatal(err)
	}
	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		log.Fatal(err)
	}
	log.Printf("saved %s (%dx%d)", *out, img.Bounds().Dx(), img.Bounds().Dy())
}

func findWindow(class string, pid uint32, title string) (windows.HWND, error) {
	var found windows.HWND
	cb := syscall.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		visible, _, _ := procIsWindowVisible.Call(uintptr(hwnd))
		if visible == 0 {
			return 1
		}
		if pid != 0 {
			var p uint32
			procGetWindowThreadID.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&p)))
			if p != pid {
				return 1
			}
		}
		if class != "" {
			buf := make([]uint16, 256)
			procGetClassNameW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), 256)
			if windows.UTF16ToString(buf) != class {
				return 1
			}
		}
		if title != "" {
			buf := make([]uint16, 256)
			procGetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), 256)
			if windows.UTF16ToString(buf) != title {
				return 1
			}
		}
		found = hwnd
		return 0 // stop enumerating
	})
	procEnumWindows.Call(cb, 0)
	if found == 0 {
		return 0, fmt.Errorf("no visible window matches (class=%q pid=%d title=%q)", class, pid, title)
	}
	return found, nil
}

func capture(hwnd windows.HWND) (image.Image, error) {
	var r rect
	if ret, _, err := procGetWindowRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&r))); ret == 0 {
		return nil, fmt.Errorf("GetWindowRect: %w", err)
	}
	w, h := int(r.Right-r.Left), int(r.Bottom-r.Top)
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("window has an empty rect %dx%d", w, h)
	}

	srcDC, _, _ := procGetDC.Call(0)
	if srcDC == 0 {
		return nil, fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, srcDC)

	memDC, _, _ := procCreateCompatibleDC.Call(srcDC)
	if memDC == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(memDC)

	bmp, _, _ := procCreateCompatibleBitmap.Call(srcDC, uintptr(w), uintptr(h))
	if bmp == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap failed")
	}
	defer procDeleteObject.Call(bmp)
	procSelectObject.Call(memDC, bmp)

	// PrintWindow + PW_RENDERFULLCONTENT 让 DWM 把窗口的合成结果画进来：
	// mygo 用 DirectComposition，窗口没有 redirection bitmap，BitBlt 只能读到桌面。
	const pwRenderFullContent = 2
	if ret, _, _ := procPrintWindow.Call(uintptr(hwnd), memDC, pwRenderFullContent); ret == 0 {
		const srcCopy = 0x00CC0020
		if ret, _, err := procBitBlt.Call(memDC, 0, 0, uintptr(w), uintptr(h), srcDC,
			uintptr(r.Left), uintptr(r.Top), srcCopy); ret == 0 {
			return nil, fmt.Errorf("BitBlt: %w", err)
		}
	}

	// Top-down 32-bit DIB: one GetDIBits call, no compression.
	header := bitmapInfoHeader{
		Size:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		Width:       int32(w),
		Height:      -int32(h),
		Planes:      1,
		BitCount:    32,
		Compression: 0, // BI_RGB
	}
	buf := make([]byte, w*h*4)
	if ret, _, err := procGetDIBits.Call(memDC, bmp, 0, uintptr(h),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&header)), 0); ret == 0 {
		return nil, fmt.Errorf("GetDIBits: %w", err)
	}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			img.SetRGBA(x, y, color.RGBA{R: buf[i+2], G: buf[i+1], B: buf[i], A: 255})
		}
	}
	return img, nil
}
