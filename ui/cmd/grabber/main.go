// Command grabber captures what the desktop actually shows in a window's
// rectangle: the same pixels a person sees, for both the old WebView panel and
// the mygo one, so the two can be compared without either renderer's
// window-capture quirks.
//
//	go run ./cmd/grabber -class "MyGoWindow" -out panel.png
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	u32 = windows.NewLazySystemDLL("user32.dll")
	g32 = windows.NewLazySystemDLL("gdi32.dll")

	pEnum   = u32.NewProc("EnumWindows")
	pClass  = u32.NewProc("GetClassNameW")
	pVis    = u32.NewProc("IsWindowVisible")
	pRect   = u32.NewProc("GetWindowRect")
	pGetDC  = u32.NewProc("GetDC")
	pRelDC  = u32.NewProc("ReleaseDC")
	pCDC    = g32.NewProc("CreateCompatibleDC")
	pCBM    = g32.NewProc("CreateCompatibleBitmap")
	pSel    = g32.NewProc("SelectObject")
	pBlt    = g32.NewProc("BitBlt")
	pGetDIB = g32.NewProc("GetDIBits")
	pDelObj = g32.NewProc("DeleteObject")
	pDelDC  = g32.NewProc("DeleteDC")
	pSetFg  = u32.NewProc("SetForegroundWindow")
	pShow2  = u32.NewProc("ShowWindow")
	pPrint  = u32.NewProc("PrintWindow")
	pPid    = u32.NewProc("GetWindowThreadProcessId")
)

type rct struct{ L, T, R, B int32 }

type bih struct {
	Size         uint32
	Width        int32
	Height       int32
	Planes       uint16
	BitCount     uint16
	Compression  uint32
	SizeImage    uint32
	XPPM, YPPM   int32
	ClrUsed      uint32
	ClrImportant uint32
}

func main() {
	class := flag.String("class", "MyGoWindow", "window class name prefix")
	wantPid := flag.Uint("pid", 0, "owning process id (0 means any)")
	out := flag.String("out", "grab.png", "output png")
	noFg := flag.Bool("no-foreground", false, "do not raise the window first")
	flag.Parse()

	var hw windows.HWND
	var area int32
	// 允许抓到隐藏窗口：先把隐藏的也记下来，之后统一 ShowWindow。
	cb := syscall.NewCallback(func(w windows.HWND, _ uintptr) uintptr {
		buf := make([]uint16, 256)
		pClass.Call(uintptr(w), uintptr(unsafe.Pointer(&buf[0])), 256)
		if !strings.HasPrefix(windows.UTF16ToString(buf), *class) {
			return 1
		}
		if *wantPid != 0 {
			var p uint32
			pPid.Call(uintptr(w), uintptr(unsafe.Pointer(&p)))
			if p != uint32(*wantPid) {
				return 1
			}
		}

		var r rct
		pRect.Call(uintptr(w), uintptr(unsafe.Pointer(&r)))
		if a := (r.R - r.L) * (r.B - r.T); a > area {
			area, hw = a, w
		}
		return 1
	})
	pEnum.Call(cb, 0)
	if hw == 0 {
		log.Fatalf("no visible window with class prefix %q", *class)
	}

	if !*noFg {
		pShow2.Call(uintptr(hw), 5) // SW_SHOW
		pSetFg.Call(uintptr(hw))
		// 给合成器一点时间真正把窗口画到桌面上。
		time.Sleep(900 * time.Millisecond)
	}

	var r rct
	pRect.Call(uintptr(hw), uintptr(unsafe.Pointer(&r)))
	w, h := int(r.R-r.L), int(r.B-r.T)
	if w <= 0 || h <= 0 {
		log.Fatalf("empty rect %dx%d", w, h)
	}

	srcDC, _, _ := pGetDC.Call(0)
	if srcDC == 0 {
		log.Fatal("GetDC failed")
	}
	defer pRelDC.Call(0, srcDC)
	memDC, _, _ := pCDC.Call(srcDC)
	if memDC == 0 {
		log.Fatal("CreateCompatibleDC failed")
	}
	defer pDelDC.Call(memDC)
	bmp, _, _ := pCBM.Call(srcDC, uintptr(w), uintptr(h))
	if bmp == 0 {
		log.Fatal("CreateCompatibleBitmap failed")
	}
	defer pDelObj.Call(bmp)
	pSel.Call(memDC, bmp)

	const srcCopy = 0x00CC0020
	// PrintWindow 让窗口自己把内容画进 DC；WebView2 与 DirectComposition 的
	// 窗口用屏幕 BitBlt 拿不到内容，所以优先试它，失败或全黑再退回屏幕抓取。
	printed := false
	if ret, _, _ := pPrint.Call(uintptr(hw), memDC, 2); ret != 0 {
		printed = true
	}
	if !printed {
		if ret, _, err := pBlt.Call(memDC, 0, 0, uintptr(w), uintptr(h), srcDC,
			uintptr(r.L), uintptr(r.T), srcCopy); ret == 0 {
			log.Fatalf("BitBlt: %v", err)
		}
	}

	hdr := bih{
		Size:        uint32(unsafe.Sizeof(bih{})),
		Width:       int32(w),
		Height:      -int32(h),
		Planes:      1,
		BitCount:    32,
		Compression: 0,
	}
	buf := make([]byte, w*h*4)
	if ret, _, err := pGetDIB.Call(memDC, bmp, 0, uintptr(h),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&hdr)), 0); ret == 0 {
		log.Fatalf("GetDIBits: %v", err)
	}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * 4
			img.SetRGBA(x, y, color.RGBA{buf[i+2], buf[i+1], buf[i], 255})
		}
	}

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("saved %s (%dx%d) window at (%d,%d)\n", *out, w, h, r.L, r.T)
}
