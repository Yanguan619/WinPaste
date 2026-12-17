package cli

import (
	"bytes"
	"fmt"
	"image"
	stddraw "image/draw"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/sys/windows"
)

const (
	wsExToolWindow           = 0x00000080
	dwmwaExtendedFrameBounds = 9
	gwOwner                  = 4
	pwRenderFullContent      = 2
	srcCopy                  = 0x00CC0020
	swShowNoActivate         = 4
	swMinimize               = 6
	dpiAwarenessPerMonitorV2 = ^uintptr(3)
	maxWindowDimension       = 16384
	maxWindowPixels          = 100_000_000
)

var (
	cliUser32 = windows.NewLazySystemDLL("user32.dll")
	cliGDI32  = windows.NewLazySystemDLL("gdi32.dll")
	cliDWMAPI = windows.NewLazySystemDLL("dwmapi.dll")

	procSetProcessDPIAwareness = cliUser32.NewProc("SetProcessDpiAwarenessContext")
	procGetWindowDPIContext    = cliUser32.NewProc("GetWindowDpiAwarenessContext")
	procSetThreadDPIContext    = cliUser32.NewProc("SetThreadDpiAwarenessContext")
	procGetWindowRect          = cliUser32.NewProc("GetWindowRect")
	procGetWindowLongW         = cliUser32.NewProc("GetWindowLongW")
	procGetWindow              = cliUser32.NewProc("GetWindow")
	procIsIconic               = cliUser32.NewProc("IsIconic")
	procShowWindowAsync        = cliUser32.NewProc("ShowWindowAsync")
	procPrintWindow            = cliUser32.NewProc("PrintWindow")
	procGetDC                  = cliUser32.NewProc("GetDC")
	procGetWindowDC            = cliUser32.NewProc("GetWindowDC")
	procReleaseDC              = cliUser32.NewProc("ReleaseDC")
	procCreateCompatibleDC     = cliGDI32.NewProc("CreateCompatibleDC")
	procCreateDIBSection       = cliGDI32.NewProc("CreateDIBSection")
	procSelectObject           = cliGDI32.NewProc("SelectObject")
	procBitBlt                 = cliGDI32.NewProc("BitBlt")
	procDeleteObject           = cliGDI32.NewProc("DeleteObject")
	procDeleteDC               = cliGDI32.NewProc("DeleteDC")
	procDwmGetWindowAttribute  = cliDWMAPI.NewProc("DwmGetWindowAttribute")
)

type winRect struct {
	left, top, right, bottom int32
}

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

type windowCandidate struct {
	hwnd      uintptr
	pid       uint32
	area      int64
	visible   bool
	minimized bool
	tool      bool
	owned     bool
	tier      int
}

func captureProcess(rawProcess, output string) (captureResult, error) {
	img, black, err := captureProcessImage(rawProcess)
	if err != nil {
		return captureResult{}, err
	}
	outputPath, err := filepath.Abs(output)
	if err != nil {
		return captureResult{}, fmt.Errorf("resolve output path: %w", err)
	}
	result, err := saveCapture(img, outputPath)
	if err != nil {
		return captureResult{}, err
	}
	result.Black = black
	return result, nil
}

func captureProcessPNG(rawProcess string) (data []byte, width, height int, black bool, err error) {
	img, black, err := captureProcessImage(rawProcess)
	if err != nil {
		return nil, 0, 0, false, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, 0, 0, false, fmt.Errorf("encode PNG: %w", err)
	}
	return buf.Bytes(), img.Bounds().Dx(), img.Bounds().Dy(), black, nil
}

func captureProcessImage(rawProcess string) (*image.RGBA, bool, error) {
	process, err := normalizeProcessName(rawProcess)
	if err != nil {
		return nil, false, err
	}
	procSetProcessDPIAwareness.Call(dpiAwarenessPerMonitorV2)

	pids, err := matchingProcessIDs(process)
	if err != nil {
		return nil, false, err
	}
	if len(pids) == 0 {
		return nil, false, fmt.Errorf("no running process matches %q", process)
	}

	candidates, err := findWindowCandidates(pids)
	if err != nil {
		return nil, false, err
	}
	if len(candidates) == 0 {
		return nil, false, fmt.Errorf("process %q has no capturable top-level window", process)
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		checked := make(map[uint32]struct{})
		for _, candidate := range candidates {
			if _, ok := checked[candidate.pid]; ok {
				continue
			}
			checked[candidate.pid] = struct{}{}
			if processIsElevated(candidate.pid) {
				return nil, false, fmt.Errorf(
					"%w: target process %q is running as administrator",
					errElevationRequired,
					process,
				)
			}
		}
	}

	var fallback *image.RGBA
	var lastErr error
	for _, candidate := range candidates {
		img, black, err := captureCandidate(candidate)
		if err != nil {
			lastErr = err
			continue
		}
		if black {
			if fallback == nil {
				fallback = img
			}
			continue
		}
		return img, false, nil
	}

	if fallback != nil {
		return fallback, true, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no window could be captured")
	}
	return nil, false, fmt.Errorf(
		"could not capture %q: %w (if the target app runs elevated, restart WinPaste as administrator)",
		process,
		lastErr,
	)
}

func captureCandidate(candidate windowCandidate) (*image.RGBA, bool, error) {
	wasMinimized := isIconic(candidate.hwnd)
	if wasMinimized {
		procShowWindowAsync.Call(candidate.hwnd, swShowNoActivate)
		if !waitWindowRestored(candidate.hwnd, 750*time.Millisecond) {
			return nil, false, fmt.Errorf("window is minimized and could not be restored for capture")
		}
		defer procShowWindowAsync.Call(candidate.hwnd, swMinimize)
		time.Sleep(100 * time.Millisecond)
	}

	img, black, err := captureWindow(candidate.hwnd)
	if err == nil && black && wasMinimized {
		time.Sleep(150 * time.Millisecond)
		if retry, retryBlack, retryErr := captureWindow(candidate.hwnd); retryErr == nil && !retryBlack {
			return retry, false, nil
		}
	}
	return img, black, err
}

func isIconic(hwnd uintptr) bool {
	iconic, _, _ := procIsIconic.Call(hwnd)
	return iconic != 0
}

func waitWindowRestored(hwnd uintptr, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if !isIconic(hwnd) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func normalizeProcessName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	name = strings.Trim(name, `"`)
	name = strings.ReplaceAll(name, "/", `\`)
	if idx := strings.LastIndexByte(name, '\\'); idx >= 0 {
		name = name[idx+1:]
	}
	name = strings.ToLower(name)
	if name == "" {
		return "", fmt.Errorf("process name is empty")
	}
	if filepath.Ext(name) == "" {
		name += ".exe"
	}
	return name, nil
}

func matchingProcessIDs(process string) (map[uint32]struct{}, error) {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("enumerate processes: %w", err)
	}
	defer windows.CloseHandle(snapshot)

	matches := make(map[uint32]struct{})
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	err = windows.Process32First(snapshot, &entry)
	for err == nil {
		name := strings.ToLower(windows.UTF16ToString(entry.ExeFile[:]))
		if name == process {
			matches[entry.ProcessID] = struct{}{}
		}
		err = windows.Process32Next(snapshot, &entry)
	}
	if err != nil && err != windows.ERROR_NO_MORE_FILES {
		return nil, fmt.Errorf("enumerate processes: %w", err)
	}
	return matches, nil
}

func processIsElevated(pid uint32) bool {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(process)

	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return false
	}
	defer token.Close()
	return token.IsElevated()
}

func findWindowCandidates(pids map[uint32]struct{}) ([]windowCandidate, error) {
	candidates := make([]windowCandidate, 0)
	exStyleIndex := ^uintptr(19) // GWL_EXSTYLE (-20)

	cb := syscall.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		var pid uint32
		_, _ = windows.GetWindowThreadProcessId(hwnd, &pid)
		if _, ok := pids[pid]; !ok {
			return 1
		}

		var rect winRect
		if ok, _, _ := procGetWindowRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&rect))); ok == 0 {
			return 1
		}
		width := rect.right - rect.left
		height := rect.bottom - rect.top
		if width < 16 || height < 16 {
			return 1
		}

		visible := windows.IsWindowVisible(hwnd)
		iconic, _, _ := procIsIconic.Call(uintptr(hwnd))
		exStyle, _, _ := procGetWindowLongW.Call(uintptr(hwnd), exStyleIndex)
		owner, _, _ := procGetWindow.Call(uintptr(hwnd), gwOwner)
		tool := uint32(exStyle)&wsExToolWindow != 0
		if !visible && tool {
			return 1
		}

		candidate := windowCandidate{
			hwnd:      uintptr(hwnd),
			pid:       pid,
			area:      int64(width) * int64(height),
			visible:   visible,
			minimized: iconic != 0,
			tool:      tool,
			owned:     owner != 0,
		}
		candidate.tier = candidateTier(candidate)
		candidates = append(candidates, candidate)
		return 1
	})
	if err := windows.EnumWindows(cb, nil); err != nil {
		return nil, fmt.Errorf("enumerate windows: %w", err)
	}

	sortWindowCandidates(candidates)
	return candidates, nil
}

func sortWindowCandidates(candidates []windowCandidate) {
	sort.Slice(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.tier != b.tier {
			return a.tier < b.tier
		}
		if a.area != b.area {
			return a.area > b.area
		}
		if a.visible != b.visible {
			return a.visible
		}
		if a.minimized != b.minimized {
			return !a.minimized
		}
		if a.owned != b.owned {
			return !a.owned
		}
		return a.hwnd < b.hwnd
	})
}

func candidateTier(c windowCandidate) int {
	switch {
	case c.visible && !c.minimized && !c.tool && !c.owned:
		return 0
	case c.visible && !c.minimized && !c.tool:
		return 1
	case c.visible && !c.tool:
		return 2
	case !c.tool:
		return 3
	case c.visible && !c.minimized && !c.owned:
		return 4
	case c.visible && !c.minimized:
		return 5
	case c.visible:
		return 6
	default:
		return 7
	}
}

func captureWindow(hwnd uintptr) (*image.RGBA, bool, error) {
	restoreProcessDPIContext := pushThreadDPIContext(dpiAwarenessPerMonitorV2)
	defer restoreProcessDPIContext()

	physicalRect, err := windowRect(hwnd)
	if err != nil {
		return nil, false, err
	}
	physicalWidth := int(physicalRect.right - physicalRect.left)
	physicalHeight := int(physicalRect.bottom - physicalRect.top)
	if physicalWidth <= 0 || physicalHeight <= 0 {
		return nil, false, fmt.Errorf("window has an empty rect %dx%d", physicalWidth, physicalHeight)
	}
	if physicalWidth > maxWindowDimension || physicalHeight > maxWindowDimension ||
		int64(physicalWidth)*int64(physicalHeight) > maxWindowPixels {
		return nil, false, fmt.Errorf("window is too large to capture: %dx%d", physicalWidth, physicalHeight)
	}
	frameRect, hasFrameRect := extendedFrameBounds(hwnd)

	restoreTargetContext := pushThreadDPIContext(windowDPIContext(hwnd))
	defer restoreTargetContext()

	logicalRect, err := windowRect(hwnd)
	if err != nil {
		return nil, false, err
	}
	width := int(logicalRect.right - logicalRect.left)
	height := int(logicalRect.bottom - logicalRect.top)
	if width <= 0 || height <= 0 {
		return nil, false, fmt.Errorf("window has an empty rect %dx%d", width, height)
	}
	if width > maxWindowDimension || height > maxWindowDimension || int64(width)*int64(height) > maxWindowPixels {
		return nil, false, fmt.Errorf("window is too large to capture: %dx%d", width, height)
	}

	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return nil, false, fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, false, fmt.Errorf("CreateCompatibleDC failed")
	}
	defer procDeleteDC.Call(memDC)

	info := bitmapInfoHeader{
		size:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		width:       int32(width),
		height:      -int32(height),
		planes:      1,
		bitCount:    32,
		compression: 0,
		sizeImage:   uint32(width * height * 4),
	}
	var bits unsafe.Pointer
	bitmap, _, _ := procCreateDIBSection.Call(
		screenDC,
		uintptr(unsafe.Pointer(&info)),
		0,
		uintptr(unsafe.Pointer(&bits)),
		0,
		0,
	)
	if bitmap == 0 || bits == nil {
		return nil, false, fmt.Errorf("CreateDIBSection failed")
	}
	defer procDeleteObject.Call(bitmap)

	oldObject, _, _ := procSelectObject.Call(memDC, bitmap)
	if oldObject != 0 {
		defer procSelectObject.Call(memDC, oldObject)
	}

	pix := unsafe.Slice((*byte)(bits), width*height*4)
	captured := false
	tryPrintWindow := func(flags uintptr) bool {
		clear(pix)
		ok, _, _ := procPrintWindow.Call(hwnd, memDC, flags)
		return ok != 0
	}
	captured = tryPrintWindow(pwRenderFullContent)
	if !captured || pixelsBlack(pix) {
		if tryPrintWindow(0) {
			captured = true
		}
	}
	if (!captured || pixelsBlack(pix)) && windows.IsWindowVisible(windows.HWND(hwnd)) && !isIconic(hwnd) {
		windowDC, _, _ := procGetWindowDC.Call(hwnd)
		if windowDC == 0 {
			if !captured {
				return nil, false, fmt.Errorf("GetWindowDC failed")
			}
		} else {
			clear(pix)
			ok, _, _ := procBitBlt.Call(memDC, 0, 0, uintptr(width), uintptr(height),
				windowDC, 0, 0, srcCopy)
			procReleaseDC.Call(hwnd, windowDC)
			if ok != 0 {
				captured = true
			} else if !captured {
				return nil, false, fmt.Errorf("BitBlt failed")
			}
		}
	}
	if !captured {
		return nil, false, fmt.Errorf("window capture failed")
	}

	img := image.NewRGBA(image.Rect(0, 0, width, height))
	black := true
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			src := (y*width + x) * 4
			r, g, b := pix[src+2], pix[src+1], pix[src]
			if r != 0 || g != 0 || b != 0 {
				black = false
			}
			dst := img.PixOffset(x, y)
			img.Pix[dst+0] = r
			img.Pix[dst+1] = g
			img.Pix[dst+2] = b
			img.Pix[dst+3] = 255
		}
	}

	if physicalWidth != width || physicalHeight != height {
		scaled := image.NewRGBA(image.Rect(0, 0, physicalWidth, physicalHeight))
		xdraw.BiLinear.Scale(scaled, scaled.Bounds(), img, img.Bounds(), xdraw.Src, nil)
		img = scaled
	}
	if hasFrameRect {
		crop := image.Rect(
			int(frameRect.left-physicalRect.left),
			int(frameRect.top-physicalRect.top),
			int(frameRect.right-physicalRect.left),
			int(frameRect.bottom-physicalRect.top),
		).Intersect(img.Bounds())
		if !crop.Empty() && crop != img.Bounds() {
			cropped := image.NewRGBA(image.Rect(0, 0, crop.Dx(), crop.Dy()))
			stddraw.Draw(cropped, cropped.Bounds(), img, crop.Min, stddraw.Src)
			img = cropped
		}
	}
	return img, black, nil
}

func windowRect(hwnd uintptr) (winRect, error) {
	var rect winRect
	if ok, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rect))); ok == 0 {
		return winRect{}, fmt.Errorf("GetWindowRect failed")
	}
	return rect, nil
}

func extendedFrameBounds(hwnd uintptr) (winRect, bool) {
	var rect winRect
	status, _, _ := procDwmGetWindowAttribute.Call(
		hwnd,
		dwmwaExtendedFrameBounds,
		uintptr(unsafe.Pointer(&rect)),
		unsafe.Sizeof(rect),
	)
	if status != 0 || rect.right <= rect.left || rect.bottom <= rect.top {
		return winRect{}, false
	}
	return rect, true
}

func windowDPIContext(hwnd uintptr) uintptr {
	context, _, _ := procGetWindowDPIContext.Call(hwnd)
	return context
}

// A DPI-unaware target renders PrintWindow at its virtualized logical size.
// We capture in the target context, scale to the physical window size, and
// then crop to DWM's visible frame to remove invisible resize borders.
func pushThreadDPIContext(context uintptr) func() {
	if context == 0 {
		return func() {}
	}
	previous, _, _ := procSetThreadDPIContext.Call(context)
	if previous == 0 {
		return func() {}
	}
	return func() {
		procSetThreadDPIContext.Call(previous)
	}
}

func pixelsBlack(pix []byte) bool {
	for i := 0; i+2 < len(pix); i += 4 {
		if pix[i] != 0 || pix[i+1] != 0 || pix[i+2] != 0 {
			return false
		}
	}
	return true
}

func saveCapture(img *image.RGBA, outputPath string) (captureResult, error) {
	dir := filepath.Dir(outputPath)
	tmp, err := os.CreateTemp(dir, ".winpaste-*.png")
	if err != nil {
		return captureResult{}, fmt.Errorf("create output file: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()

	if err := png.Encode(tmp, img); err != nil {
		_ = tmp.Close()
		return captureResult{}, fmt.Errorf("encode PNG: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return captureResult{}, fmt.Errorf("write PNG: %w", err)
	}
	if err := os.Rename(tmpName, outputPath); err != nil {
		return captureResult{}, fmt.Errorf("save PNG: %w", err)
	}
	committed = true

	return captureResult{
		Path:   outputPath,
		Width:  img.Bounds().Dx(),
		Height: img.Bounds().Dy(),
	}, nil
}

func writeCaptureBytes(outputPath string, data []byte) error {
	dir := filepath.Dir(outputPath)
	tmp, err := os.CreateTemp(dir, ".winpaste-*.png")
	if err != nil {
		return fmt.Errorf("create output file: %w", err)
	}
	tmpName := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write PNG: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write PNG: %w", err)
	}
	if err := os.Rename(tmpName, outputPath); err != nil {
		return fmt.Errorf("save PNG: %w", err)
	}
	committed = true
	return nil
}
