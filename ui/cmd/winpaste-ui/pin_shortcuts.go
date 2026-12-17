package main

import (
	"log"

	"github.com/egoist/mygo"
	"github.com/winpaste/ui/internal/shot"
)

var clickThroughShortcut string

// pinToast surfaces pin-shortcut failures in the panel; nil before the panel
// exists. Called on the main thread.
var pinToast func(string)

// registerPinShortcuts installs the pin-level global keys that must work
// without a focused pin window. Per-pin keys (1-8, R, G, L, T, V, H, Space,
// F2, Tab, arrows) run while that pin has focus.
func registerPinShortcuts(shots *shot.Manager) {
	registerGlobal("Ctrl+2", func() { shots.PinClipboard() })
	registerGlobal("Ctrl+3", func() { mygo.RunOnMain(shots.RestoreLastClosed) })
	registerGlobal("Ctrl+Shift+2", func() { mygo.RunOnMain(shots.HideAllPins) })
	registerGlobal("Alt+2", func() { mygo.RunOnMain(shots.CloseAllPins) })
}

func registerClickThroughShortcut(shots *shot.Manager, settings map[string]string) {
	acc := settings["app.pin_clickthrough_hotkey"]
	if acc == "" {
		acc = "Ctrl+Alt+P"
	}
	if acc == clickThroughShortcut {
		return
	}
	if clickThroughShortcut != "" {
		mygo.GlobalShortcut.Unregister(clickThroughShortcut)
	}
	clickThroughShortcut = ""
	if err := mygo.GlobalShortcut.Register(acc, func() {
		mygo.RunOnMain(shots.ToggleClickThroughAll)
	}); err != nil {
		log.Printf("pin: click-through shortcut %s: %v", acc, err)
		if pinToast != nil {
			mygo.RunOnMain(func() { pinToast("鼠标穿透快捷键 " + acc + " 不可用") })
		}
		return
	}
	clickThroughShortcut = acc
}

func registerGlobal(acc string, fn func()) {
	if err := mygo.GlobalShortcut.Register(acc, fn); err != nil {
		log.Printf("pin: shortcut %s: %v", acc, err)
	}
}
