//go:build !windows

package panel

import "github.com/egoist/mygo/ui"

func backdropOf(uintptr) *ui.Bitmap { return nil }
