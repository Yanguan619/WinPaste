package panel

import (
	s "github.com/egoist/mygo/style"
	"github.com/winpaste/ui/internal/uimotion"
)

func animateColors() s.Attr   { return uimotion.Colors() }
func animateReveal() s.Attr   { return uimotion.Reveal() }
func animateCollapse() s.Attr { return uimotion.Collapse() }
