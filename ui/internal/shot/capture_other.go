//go:build !windows && !noscreencapture

package shot

import (
	"errors"
	"image"
)

var errUnsupported = errors.New("screenshot capture is Windows-only")

type screenShot struct {
	img    *image.RGBA
	phys   image.Rectangle
	cursor image.Point
}

func captureMonitor() (*screenShot, error) { return nil, errUnsupported }

func forwardWheel(uintptr, int32, int32, bool) bool { return false }

func captureVirtualScreen() (*screenShot, error) { return nil, errUnsupported }

func CursorPos() (image.Point, error) { return image.Point{}, errUnsupported }

func setWindowPhysical(uintptr, image.Rectangle) {}

func windowPhysical(uintptr) image.Rectangle { return image.Rectangle{} }

func windowScale(uintptr) float64 { return 1 }

func captureWindowImage(uintptr) *image.RGBA { return nil }

func writeImageToClipboard(*image.RGBA) error { return errUnsupported }

func writeTextToClipboard(string) error { return errUnsupported }

func sendCtrlV() {}

func moveSystemCursor(int, int) {}
