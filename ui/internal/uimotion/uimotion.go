// Package uimotion holds the shared transition curves of WinPaste's mygo UI.
package uimotion

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	colors = &ui.Transition{
		Colors:    true,
		Animation: ui.Animation{Duration: 120 * time.Millisecond, Ease: ui.EaseOut},
	}
	reveal = &ui.Transition{
		Opacity:   true,
		Pose:      true,
		Animation: ui.Animation{Duration: 160 * time.Millisecond, Ease: ui.EaseOut},
	}
	collapse = &ui.Transition{
		Opacity:   true,
		Animation: ui.Animation{Duration: 200 * time.Millisecond, Ease: ui.EaseOut},
	}
)

// Colors fades background, border and text colors between states.
func Colors() s.Attr { return ui.Animate(colors) }

// Reveal fades and slides an element as it appears or leaves.
func Reveal() s.Attr { return ui.Animate(reveal) }

// Collapse animates an element's room when its Enter/Exit collapses it.
func Collapse() s.Attr { return ui.Animate(collapse) }
