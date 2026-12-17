//go:build !windows

package winframe

// Refresh is a no-op outside Windows.
func Refresh(uintptr) {}

// ClientOffTop is false outside Windows.
func ClientOffTop(uintptr) bool { return false }
