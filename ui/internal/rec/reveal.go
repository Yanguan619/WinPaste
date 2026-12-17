//go:build !noscreencapture

package rec

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// revealFile opens Explorer with path selected. If the clip was moved or
// deleted, it falls back to its containing folder instead of silently doing
// nothing.
func revealFile(path string) error {
	target, args := revealArgs(path)
	cmd := exec.Command(target, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

func revealArgs(path string) (string, []string) {
	if _, err := os.Stat(path); err != nil {
		return "explorer.exe", []string{filepath.Dir(path)}
	}
	return "explorer.exe", []string{"/select,", path}
}
