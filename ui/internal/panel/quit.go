package panel

import "sync/atomic"

// quitting lets windows close for real. The panel normally hides on close so
// Win+V can summon it again; during application quit that would cancel the
// quit sequence instead.
var quitting atomic.Bool

// SetQuitting marks the app as exiting, so OnClose handlers stop preventing
// the window close.
func SetQuitting(v bool) { quitting.Store(v) }

// Quitting reports whether the app is exiting.
func Quitting() bool { return quitting.Load() }
