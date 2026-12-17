//go:build windows && !noscreencapture

package shot

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	clipShell32              = syscall.NewLazyDLL("shell32.dll")
	procGetClipboardData     = clipUser32.NewProc("GetClipboardData")
	procIsClipboardFormat    = clipUser32.NewProc("IsClipboardFormatAvailable")
	procRegisterClipboardFmt = clipUser32.NewProc("RegisterClipboardFormatW")
	procGlobalSize           = clipKernel.NewProc("GlobalSize")
	procDragQueryFileW       = clipShell32.NewProc("DragQueryFileW")
)

const (
	cfHDrop  = 15
	cfBitmap = 2
)

func acquireClipboard() error {
	for i := 0; i < 10; i++ {
		if ok, _, _ := procOpenClipboard.Call(0); ok != 0 {
			return nil
		}
		time.Sleep(12 * time.Millisecond)
	}
	return fmt.Errorf("OpenClipboard failed")
}

func clipboardHandle(format uintptr) uintptr {
	h, _, _ := procGetClipboardData.Call(format)
	return h
}

func clipboardPNGFormat() uintptr {
	name, _ := syscall.UTF16PtrFromString("PNG")
	f, _, _ := procRegisterClipboardFmt.Call(uintptr(unsafe.Pointer(name)))
	return f
}

func readClipboardImage() (*image.RGBA, error) {
	clipboardMu.Lock()
	defer clipboardMu.Unlock()
	if err := acquireClipboard(); err != nil {
		return nil, err
	}
	defer procCloseClipboard.Call()

	if f := clipboardPNGFormat(); f != 0 {
		if h := clipboardHandle(f); h != 0 {
			if img := decodeGlobalPNG(h); img != nil {
				return img, nil
			}
		}
	}
	if h := clipboardHandle(cfDIB); h != 0 {
		return decodeGlobalDIB(h)
	}
	if h := clipboardHandle(cfBitmap); h != 0 {
		return decodeGlobalBitmap(h)
	}
	return nil, fmt.Errorf("no image on clipboard")
}

func globalBytes(h uintptr) []byte {
	ptr, _, _ := procGlobalLock.Call(h)
	if ptr == 0 {
		return nil
	}
	defer procGlobalUnlock.Call(h)
	size, _, _ := procGlobalSize.Call(h)
	if size == 0 {
		return nil
	}
	out := make([]byte, int(size))
	copy(out, unsafe.Slice((*byte)(win32Pointer(ptr)), int(size)))
	return out
}

func decodeGlobalPNG(h uintptr) *image.RGBA {
	raw := globalBytes(h)
	if len(raw) < 8 {
		return nil
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	return toRGBA(src)
}

func decodeGlobalDIB(h uintptr) (*image.RGBA, error) {
	raw := globalBytes(h)
	if len(raw) < 40 {
		return nil, fmt.Errorf("short DIB")
	}
	header := int(binary.LittleEndian.Uint32(raw[0:]))
	w := int(int32(binary.LittleEndian.Uint32(raw[4:])))
	hgt := int(int32(binary.LittleEndian.Uint32(raw[8:])))
	bpp := int(binary.LittleEndian.Uint16(raw[14:]))
	comp := binary.LittleEndian.Uint32(raw[16:])
	clrUsed := int(binary.LittleEndian.Uint32(raw[32:]))
	if header < 40 || header > len(raw) {
		return nil, fmt.Errorf("bad DIB header")
	}
	topDown := hgt < 0
	if topDown {
		hgt = -hgt
	}
	if w <= 0 || hgt <= 0 || w > 20000 || hgt > 20000 {
		return nil, fmt.Errorf("bad DIB size %dx%d", w, hgt)
	}
	if bpp != 24 && bpp != 32 {
		return nil, fmt.Errorf("unsupported DIB depth %d", bpp)
	}
	off := header
	if comp == 3 && header == 40 {
		off += 12
	}
	if clrUsed > 0 {
		off += clrUsed * 4
	}
	stride := ((w*bpp + 31) / 32) * 4
	if off+stride*hgt > len(raw) {
		return nil, fmt.Errorf("truncated DIB")
	}
	out := image.NewRGBA(image.Rect(0, 0, w, hgt))
	anyAlpha := false
	for y := 0; y < hgt; y++ {
		srcY := y
		if !topDown {
			srcY = hgt - 1 - y
		}
		row := raw[off+srcY*stride:]
		for x := 0; x < w; x++ {
			i := x * (bpp / 8)
			b, g, r := row[i], row[i+1], row[i+2]
			a := uint8(255)
			if bpp == 32 {
				a = row[i+3]
				if a != 0 {
					anyAlpha = true
				}
			}
			out.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: a})
		}
	}
	if bpp == 32 && !anyAlpha {
		for y := 0; y < hgt; y++ {
			for x := 0; x < w; x++ {
				i := out.PixOffset(x, y)
				out.Pix[i+3] = 255
			}
		}
	}
	return out, nil
}

func decodeGlobalBitmap(h uintptr) (*image.RGBA, error) {
	return nil, fmt.Errorf("CF_BITMAP unsupported")
}

func readClipboardText() (string, error) {
	clipboardMu.Lock()
	defer clipboardMu.Unlock()
	if err := acquireClipboard(); err != nil {
		return "", err
	}
	defer procCloseClipboard.Call()
	h := clipboardHandle(cfUnicodeText)
	if h == 0 {
		return "", fmt.Errorf("no text")
	}
	raw := globalBytes(h)
	if len(raw) < 2 {
		return "", fmt.Errorf("empty text")
	}
	units := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		v := binary.LittleEndian.Uint16(raw[i:])
		if v == 0 {
			break
		}
		units = append(units, v)
	}
	return syscall.UTF16ToString(units), nil
}

func readClipboardImageFile() (string, error) {
	clipboardMu.Lock()
	defer clipboardMu.Unlock()
	if ok, _, _ := procIsClipboardFormat.Call(cfHDrop); ok == 0 {
		return "", fmt.Errorf("no files")
	}
	if err := acquireClipboard(); err != nil {
		return "", err
	}
	defer procCloseClipboard.Call()
	h := clipboardHandle(cfHDrop)
	if h == 0 {
		return "", fmt.Errorf("no HDROP")
	}
	n, _, _ := procDragQueryFileW.Call(h, ^uintptr(0), 0, 0)
	for i := uintptr(0); i < n; i++ {
		var buf [1024]uint16
		got, _, _ := procDragQueryFileW.Call(h, i,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if got == 0 {
			continue
		}
		path := syscall.UTF16ToString(buf[:got])
		switch strings.ToLower(filepath.Ext(path)) {
		case ".png", ".jpg", ".jpeg", ".gif", ".bmp", ".webp":
			return path, nil
		}
	}
	return "", fmt.Errorf("no image file")
}
