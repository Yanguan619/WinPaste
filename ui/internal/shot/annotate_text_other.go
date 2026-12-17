//go:build !windows && !noscreencapture

package shot

import "image"

// drawExportTexts is a no-op where GDI is unavailable. The window itself is
// Windows-only; this keeps the package testable elsewhere.
func drawExportTexts(img *image.RGBA, texts []exportText) {}
