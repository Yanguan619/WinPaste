//go:build noscreencapture

// Package rec exposes no-op recording APIs when the build excludes the
// screen-capture UI.
package rec

import (
	"image"

	"github.com/winpaste/ui/internal/proto"
)

const (
	// BarWidth and BarHeight mirror the real control bar's DIP size.
	BarWidth  = 320
	BarHeight = 46

	// BuildScreenCapture reports whether this build includes the recording UI.
	BuildScreenCapture = false
)

// StartOptions is the no-op recording request shape.
type StartOptions struct {
	Rect       image.Rectangle
	HWND       uintptr
	App        string
	Title      string
	BarX, BarY int
	Quick      bool
}

// Manager is the no-op stand-in for the recording manager.
type Manager struct{}

// New returns a manager that ignores every request.
func New(func(proto.Msg) error) *Manager { return &Manager{} }

func (m *Manager) Configure(map[string]string)     {}
func (m *Manager) Failed(string)                   {}
func (m *Manager) Finish()                         {}
func (m *Manager) OpenAnnotations()                {}
func (m *Manager) Recording() bool                 { return false }
func (m *Manager) Saved(string)                    {}
func (m *Manager) Saving() bool                    { return false }
func (m *Manager) SavingHint()                     {}
func (m *Manager) Start(image.Rectangle, int, int) {}
func (m *Manager) StartWith(StartOptions)          {}
func (m *Manager) Started()                        {}
func (m *Manager) Stop(bool)                       {}
func (m *Manager) TogglePause()                    {}
