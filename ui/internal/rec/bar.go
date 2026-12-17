//go:build !noscreencapture

package rec

import (
	"github.com/egoist/mygo"
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/uibg"
	"github.com/winpaste/ui/internal/uimotion"
)

var (
	barBG   = sty.RGB(28, 28, 32)
	barFG   = sty.RGB(236, 236, 240)
	barDim  = sty.RGB(160, 160, 168)
	recRed  = sty.RGB(235, 64, 64)
	barLine = sty.RGB(70, 70, 78)
)

// showBar creates the floating control bar at DIP x, y. It never activates:
// the app the user was in keeps the keyboard while recording.
func (s *session) showBar(x, y int) {
	s.clockSig = ui.NewSignal("00:00")
	s.stateSig = ui.NewSignal(false)
	s.savingSig = ui.NewSignal(false)
	s.savedSig = ui.NewSignal(false)
	s.win = mygo.NewWindow(mygo.WindowOptions{
		Title:           "WinPaste 录制",
		Width:           BarWidth,
		Height:          BarHeight,
		X:               x,
		Y:               y,
		Hidden:          true,
		Frameless:       true,
		Transparent:     true,
		Panel:           true,
		AlwaysOnTop:     true,
		SkipTaskbar:     true,
		DisableFocus:    true,
		DisableResize:   true,
		DisableMove:     true,
		DisableMinimize: true,
		DisableMaximize: true,
		DisableShadow:   true,
		CornerRadius:    0,
		Content:         ui.View(s.view),
	})
	excludeFromCapture(s.win.NativeHandle())
	s.win.ShowInactive()
}

func (s *session) ensureSignals() {
	if s.savingSig == nil {
		s.savingSig = ui.NewSignal(false)
	}
	if s.savedSig == nil {
		s.savedSig = ui.NewSignal(false)
	}
	if s.stateSig == nil {
		s.stateSig = ui.NewSignal(false)
	}
	if s.clockSig == nil {
		s.clockSig = ui.NewSignal("00:00")
	}
}

func (s *session) view() {
	if !s.barBG {
		s.barBG = true
		uibg.Clear()
	}
	s.ensureSignals()
	row := ui.Row().
		Style(sty.Width(sty.Fill), sty.Height(sty.Fill),
			sty.PaddingX(10), sty.Gap(8), sty.Align(sty.Center),
			sty.Radius(8), sty.Background(barBG),
			sty.BorderWidth(1), sty.BorderColor(barLine))
	row.Children(func() {
		ui.Box().Style(sty.Width(9), sty.Height(9), sty.Radius(5),
			sty.Background(recRed))
		ui.Text(s.clockSig).
			Style(sty.FontSize(13), sty.TextColor(barFG))
		ui.Show(s.savedSig, func() {}, func() {
			if s.app != "" {
				ui.Text(s.app).
					Style(sty.FontSize(11), sty.TextColor(barDim),
						sty.MaxWidth(72), sty.SingleLine(true))
			}
		})
		ui.Show(s.savedSig, func() {
			s.button("打开文件夹", s.openSavedFolder)
			s.button("重新录制", s.restart)
			s.button("关闭", s.destroy)
		}, func() {
			ui.Show(s.savingSig, func() {
				ui.Text("保存中…").Style(sty.FontSize(11), sty.TextColor(barDim))
			}, func() {
				ui.Show(s.stateSig, func() {
					ui.Text("已暂停").Style(sty.FontSize(11), sty.TextColor(barDim))
				}, func() {
					ui.Text("录制中").Style(sty.FontSize(11), sty.TextColor(barDim))
				})
				s.button("标注", func() { s.mgr.OpenAnnotations() })
				ui.Show(s.stateSig, func() {
					s.button("继续", s.mgr.TogglePause)
				}, func() {
					s.button("暂停", s.mgr.TogglePause)
				})
				s.button("完成", func() { s.mgr.Finish() })
				s.button("取消", func() { s.mgr.Stop(true) })
			})
		})
	})
}

func (s *session) button(label string, fn func()) {
	ui.Text(label).
		Style(sty.PaddingX(8), sty.PaddingY(4), sty.Radius(4),
			sty.FontSize(12), sty.TextColor(barFG),
			sty.Hover(sty.Background(sty.RGB(60, 60, 68))), uimotion.Colors()).
		OnClick(fn)
}
