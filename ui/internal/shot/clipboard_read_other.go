//go:build !windows && !noscreencapture

package shot

import (
	"fmt"
	"image"
)

func readClipboardImage() (*image.RGBA, error) { return nil, fmt.Errorf("windows only") }
func readClipboardText() (string, error)       { return "", fmt.Errorf("windows only") }
func readClipboardImageFile() (string, error)  { return "", fmt.Errorf("windows only") }
