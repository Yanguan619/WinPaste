package main

import (
	"log"
	"os"

	"github.com/egoist/mygo"
	"github.com/winpaste/ui/internal/panel"
	"golang.org/x/sys/windows"
)

// restartApp relaunches the Go host, which in turn loads a fresh engine DLL.
//
// The engine must never relaunch itself: the installed entry point is the Go
// host (`WinPaste.exe`) and the engine is an in-process DLL. The engine asks
// the host over IPC instead.
func restartApp(admin bool) error {
	panel.SetQuitting(true)
	if hostStickies != nil {
		hostStickies.CloseAll()
	}
	if admin {
		if err := relaunchAsAdmin(); err != nil {
			log.Printf("host: restart as admin: %v", err)
			// UAC was cancelled (or the shell refused): stay in this instance.
			panel.SetQuitting(false)
			return err
		}
		mygo.App.Quit()
		return nil
	}
	mygo.App.Relaunch()
	return nil
}

func isElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

// relaunchAsAdmin starts another copy of the host through the UAC prompt. The
// new process waits for this one's single-instance lock, then takes over.
func relaunchAsAdmin() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}
