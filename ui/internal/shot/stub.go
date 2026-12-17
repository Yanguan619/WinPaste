//go:build noscreencapture

// Package shot exposes no-op screenshot and pin APIs when the build excludes
// the screen-capture UI.
package shot

import (
	"errors"
	"image"

	"github.com/egoist/mygo"
	"github.com/winpaste/ui/internal/proto"
	"github.com/winpaste/ui/internal/rec"
)

// BuildScreenCapture reports whether this build includes the screenshot UI.
const BuildScreenCapture = false

// Manager is the no-op stand-in for the screenshot manager.
type Manager struct{}

// New returns a manager that ignores every request.
func New(func(proto.Msg) error) *Manager { return &Manager{} }

func (m *Manager) Capture()                              {}
func (m *Manager) CaptureAll()                           {}
func (m *Manager) CaptureMode(string)                    {}
func (m *Manager) CloseAllPins()                         {}
func (m *Manager) Configure(map[string]string)           {}
func (m *Manager) HandleOcrResult(proto.Msg)             {}
func (m *Manager) HandleQrResult(proto.Msg)              {}
func (m *Manager) HandleUiaElement(proto.Msg)            {}
func (m *Manager) HandleUiaScroll(proto.Msg)             {}
func (m *Manager) HideAllPins()                          {}
func (m *Manager) PinClipboard()                         {}
func (m *Manager) PinImage(*image.RGBA, image.Rectangle) {}
func (m *Manager) PinMenu() []*mygo.MenuItem             { return nil }
func (m *Manager) Record()                               {}
func (m *Manager) RecordQuick()                          {}
func (m *Manager) RestoreLastClosed()                    {}
func (m *Manager) SetMenuRefresh(func())                 {}
func (m *Manager) SetRecorder(*rec.Manager)              {}
func (m *Manager) ToggleClickThroughAll()                {}

// RenderDemo reports that screenshots are not part of this build.
func RenderDemo(string) error {
	return errors.New("此构建未包含截屏功能")
}
