//go:build !noscreencapture

package rec

import (
	"time"

	"github.com/egoist/mygo"
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/uibg"
	"github.com/winpaste/ui/internal/uimotion"
)

var (
	exportFormats = []string{"mp4", "gif", "webp"}
	exportSpeeds  = []float64{0.2, 0.5, 1, 1.5, 2}
)

type exportState struct {
	sess   *session
	format int
	speed  int

	formatSig [3]*ui.Signal[bool]
	speedSig  [5]*ui.Signal[bool]
	win       *mygo.Window
	bgClear   bool
}

func (s *session) showExport() {
	if s.exportWin != nil {
		return
	}
	state := &exportState{sess: s, format: 0, speed: 2}
	if s.opt.Quick {
		state.format = 0
	}
	for i := range state.formatSig {
		state.formatSig[i] = ui.NewSignal(i == state.format)
	}
	for i := range state.speedSig {
		state.speedSig[i] = ui.NewSignal(i == state.speed)
	}
	x := s.barX
	y := s.barY + BarHeight + 8
	state.win = mygo.NewWindow(mygo.WindowOptions{
		Title:           "WinPaste 导出录屏",
		Width:           340,
		Height:          136,
		X:               x,
		Y:               y,
		Hidden:          true,
		Frameless:       true,
		Transparent:     true,
		Panel:           true,
		AlwaysOnTop:     true,
		SkipTaskbar:     true,
		DisableResize:   true,
		DisableMove:     true,
		DisableMinimize: true,
		DisableMaximize: true,
		DisableShadow:   true,
		CornerRadius:    8,
		Content:         ui.View(state.view),
	})
	excludeFromCapture(state.win.NativeHandle())
	s.exportWin = state.win
	// Take focus: the recording is paused here, and Enter/Esc on this panel
	// must work without reaching for the mouse.
	state.win.Show()
	state.win.Focus()

	// Do not leave a paused recording open forever if the UI is ignored.
	time.AfterFunc(60*time.Second, func() {
		mygo.RunOnMain(func() {
			if s.exportWin == state.win {
				s.mgr.export(s, "mp4", 1)
			}
		})
	})
}

func (e *exportState) view() {
	if !e.bgClear {
		e.bgClear = true
		uibg.Clear()
	}
	box := ui.Box().
		Style(sty.Width(sty.Fill), sty.Height(sty.Fill), sty.Padding(12),
			sty.Gap(8), sty.Radius(8), sty.Background(sty.RGB(28, 28, 32)),
			sty.BorderWidth(1), sty.BorderColor(sty.RGB(70, 70, 78)))
	box.Children(func() {
		ui.Shortcut(0, ui.KeyEscape, e.discard)
		ui.Shortcut(0, ui.KeyEnter, e.exportNow)
		ui.Text("导出录屏").
			Style(sty.FontSize(13), sty.TextColor(sty.RGB(236, 236, 240)))
		if e.sess.opt.Quick {
			ui.Text("快速录制固定导出 MP4").
				Style(sty.FontSize(11), sty.TextColor(sty.RGB(160, 160, 168)))
		} else {
			row := ui.Row().Style(sty.Gap(6), sty.Align(sty.Center))
			row.Children(func() {
				ui.Text("格式").Style(sty.FontSize(11), sty.TextColor(sty.RGB(160, 160, 168)))
				for i, f := range exportFormats {
					e.formatButton(i, f)
				}
			})
		}
		row2 := ui.Row().Style(sty.Gap(6), sty.Align(sty.Center))
		row2.Children(func() {
			ui.Text("倍速").Style(sty.FontSize(11), sty.TextColor(sty.RGB(160, 160, 168)))
			for i, speed := range exportSpeeds {
				e.speedButton(i, speed)
			}
		})
		row3 := ui.Row().Style(sty.Gap(8), sty.Align(sty.Center))
		row3.Children(func() {
			e.actionButton("丢弃 (Esc)", e.discard)
			e.actionButton("导出 (Enter)", e.exportNow)
		})
	})
}

// discard throws the paused recording away.
func (e *exportState) discard() {
	e.close()
	e.sess.mgr.Stop(true)
}

// exportNow finalizes with the selected format and speed.
func (e *exportState) exportNow() {
	format := exportFormats[e.format]
	speed := exportSpeeds[e.speed]
	e.close()
	e.sess.mgr.export(e.sess, format, speed)
}

func (e *exportState) formatButton(i int, label string) {
	apply := func() {
		e.format = i
		for j := range e.formatSig {
			e.formatSig[j].Set(j == i)
		}
	}
	ui.Show(e.formatSig[i], func() {
		e.chip(label, true, apply)
	}, func() {
		e.chip(label, false, apply)
	})
}

func (e *exportState) speedButton(i int, speed float64) {
	apply := func() {
		e.speed = i
		for j := range e.speedSig {
			e.speedSig[j].Set(j == i)
		}
	}
	label := "1×"
	if speed != 1 {
		label = trimSpeed(speed) + "×"
	}
	ui.Show(e.speedSig[i], func() {
		e.chip(label, true, apply)
	}, func() {
		e.chip(label, false, apply)
	})
}

func trimSpeed(speed float64) string {
	switch speed {
	case 0.2:
		return "0.2"
	case 0.5:
		return "0.5"
	case 1.5:
		return "1.5"
	case 2:
		return "2"
	}
	return "1"
}

func (e *exportState) chip(label string, active bool, fn func()) {
	col := sty.RGB(236, 236, 240)
	bg := sty.RGB(48, 48, 56)
	if active {
		col = sty.RGB(255, 255, 255)
		bg = sty.RGB(66, 110, 200)
	}
	ui.Text(label).
		Style(sty.PaddingX(8), sty.PaddingY(4), sty.Radius(4), sty.FontSize(11),
			sty.TextColor(col), sty.Background(bg),
			sty.Hover(sty.Background(sty.RGB(70, 70, 80))), uimotion.Colors()).
		OnClick(fn)
}

func (e *exportState) actionButton(label string, fn func()) {
	ui.Text(label).
		Style(sty.PaddingX(12), sty.PaddingY(4), sty.Radius(4), sty.FontSize(12),
			sty.TextColor(sty.RGB(236, 236, 240)),
			sty.Hover(sty.Background(sty.RGB(60, 60, 68))), uimotion.Colors()).
		OnClick(fn)
}

func (e *exportState) close() {
	if e.win != nil {
		e.win.Destroy()
		e.sess.exportWin = nil
		e.win = nil
	}
}
