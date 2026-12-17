//go:build !noscreencapture

package shot

import (
	"runtime/debug"
	"sync"
	"time"
)

// captureReleaseDelay lets a closed capture's buffers become unreachable
// before the collection runs.
var captureReleaseDelay = 700 * time.Millisecond

// freeOSMemory is debug.FreeOSMemory, a variable so tests can watch the
// schedule without collecting.
var freeOSMemory = debug.FreeOSMemory

var captureRelease struct {
	sync.Mutex
	scheduled bool
}

// releaseCaptureMemorySoon gives the pages of a closed capture's buffers back
// to Windows. Go frees the objects on its own, but keeps their pages for later
// allocations: a full-screen capture is tens of MB and a long screenshot is
// more, so a clipboard app that idles between captures would hold them until
// the scavenger gets to them minutes later. One collection after a close hands
// them back, off the main thread, so the close itself does not wait.
func releaseCaptureMemorySoon() {
	captureRelease.Lock()
	if captureRelease.scheduled {
		captureRelease.Unlock()
		return
	}
	captureRelease.scheduled = true
	captureRelease.Unlock()

	go func() {
		defer func() {
			captureRelease.Lock()
			captureRelease.scheduled = false
			captureRelease.Unlock()
		}()
		time.Sleep(captureReleaseDelay)
		freeOSMemory()
	}()
}
