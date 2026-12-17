// Package uibg clears the opaque background mygo paints behind a native view.
package uibg

import (
	sty "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Clear makes the window's root background transparent, so the desktop shows
// wherever the view paints nothing. A native mygo window otherwise fills its
// whole client area with the theme's Background, which turns a transparent
// window into an opaque rectangle: a pin loses its shadow margin and the live
// annotation canvas blacks out the recorded area. Call it once, from inside
// the window's view; setting the themes again on every rebuild would request
// another frame each time.
func Clear() {
	c := ui.Current()
	if c == nil {
		return
	}
	base := c.Theme()
	if base == nil {
		base = ui.DarkTheme()
	}
	light, dark := *base, *base
	light.Background, dark.Background = sty.Transparent, sty.Transparent
	c.SetThemes(&light, &dark)
}
