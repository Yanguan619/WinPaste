package cli

import (
	"os"

	"golang.org/x/sys/windows"
)

var procAttachConsole = windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")

func attachConsole() {
	// ATTACH_PARENT_PROCESS is harmless when already attached; a GUI process
	// may also inherit console handles without being attached, so always try.
	procAttachConsole.Call(^uintptr(0))

	stdoutOK := fileHandleValid(os.Stdout)
	stderrOK := fileHandleValid(os.Stderr)
	if stdoutOK && stderrOK {
		return
	}

	if !stdoutOK {
		os.Stdout = reopenStandardHandle(windows.STD_OUTPUT_HANDLE, "stdout", os.Stdout)
	}
	if !stderrOK {
		os.Stderr = reopenStandardHandle(windows.STD_ERROR_HANDLE, "stderr", os.Stderr)
	}
}

func fileHandleValid(file *os.File) bool {
	if file == nil {
		return false
	}
	return handleValid(windows.Handle(file.Fd()))
}

func handleValid(handle windows.Handle) bool {
	if handle == 0 || handle == windows.InvalidHandle {
		return false
	}
	kind, err := windows.GetFileType(handle)
	return err == nil && kind != windows.FILE_TYPE_UNKNOWN
}

func reopenStandardHandle(which uint32, name string, fallback *os.File) *os.File {
	if handle, err := windows.GetStdHandle(which); err == nil && handleValid(handle) {
		return os.NewFile(uintptr(handle), name)
	}
	file, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0)
	if err != nil {
		return fallback
	}
	_ = windows.SetStdHandle(which, windows.Handle(file.Fd()))
	return file
}
