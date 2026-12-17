//go:build !windows && !noscreencapture

package shot

import "image"

func enumerateSnapTargets(image.Rectangle, float32, float32, uint32) []snapTarget {
	return nil
}

func altHeld() bool { return false }
