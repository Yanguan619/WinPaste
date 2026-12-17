package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const captureBrokerTaskName = "WinPasteCaptureBroker"

func runCaptureBrokerControl(args []string) int {
	if len(args) != 1 {
		printCaptureBrokerUsage(os.Stdout)
		return 2
	}
	attachConsole()
	switch strings.ToLower(strings.TrimSpace(args[0])) {
	case "install":
		return runCaptureBrokerTaskInstall(false)
	case "uninstall":
		return runCaptureBrokerTaskInstall(true)
	case "status":
		return runCaptureBrokerStatus()
	case "help", "-h", "--help":
		printCaptureBrokerUsage(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "winpaste: unknown capture-broker action %q\n\n", args[0])
		printCaptureBrokerUsage(os.Stderr)
		return 2
	}
}

func runCaptureBrokerTaskInstall(uninstall bool) int {
	action := "install"
	if uninstall {
		action = "uninstall"
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "winpaste: resolve executable path: %v\n", err)
			return 1
		}
		if !uninstall {
			if err := ensureCaptureBrokerExecutableProtected(exe); err != nil {
				fmt.Fprintf(os.Stderr, "winpaste: %v\n", err)
				return 1
			}
		}
		code, err := shellExecuteRunAsExit(exe, "_capture-broker-"+action)
		if err != nil {
			fmt.Fprintf(os.Stderr, "winpaste: %v\n", err)
			return 1
		}
		if code != 0 {
			fmt.Fprintf(os.Stderr, "winpaste: capture broker %s failed (exit %d)\n", action, code)
			return int(code)
		}
		fmt.Printf("capture broker %s complete\n", action)
		return 0
	}
	return runCaptureBrokerTaskElevated(uninstall)
}

func runCaptureBrokerTaskElevated(uninstall bool) int {
	if !windows.GetCurrentProcessToken().IsElevated() {
		fmt.Fprintln(os.Stderr, "winpaste: capture broker task changes require administrator privileges")
		return 2
	}
	var err error
	if uninstall {
		err = uninstallCaptureBrokerTask()
	} else {
		err = installCaptureBrokerTask()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "winpaste: %v\n", err)
		return 1
	}
	return 0
}

func runCaptureBrokerStatus() int {
	installed := captureBrokerTaskInstalled()
	running := pingCaptureBroker() == nil
	fmt.Printf("installed=%t running=%t\n", installed, running)
	if installed && !running {
		return 1
	}
	return 0
}

func installCaptureBrokerTask() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable path: %w", err)
	}
	if err := ensureCaptureBrokerExecutableProtected(exe); err != nil {
		return err
	}
	command := fmt.Sprintf("\"%s\" _capture-broker", exe)
	if output, err := runSchtasks(
		"/Create",
		"/TN", captureBrokerTaskName,
		"/TR", command,
		"/SC", "ONLOGON",
		"/RL", "HIGHEST",
		"/F",
	); err != nil {
		return fmt.Errorf("create capture broker task: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if output, err := runSchtasks("/Run", "/TN", captureBrokerTaskName); err != nil {
		return fmt.Errorf("start capture broker task: %w: %s", err, strings.TrimSpace(string(output)))
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		if pingCaptureBroker() == nil {
			fmt.Println("capture broker installed and running")
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("capture broker task was created but the broker did not become reachable")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func uninstallCaptureBrokerTask() error {
	if !captureBrokerTaskInstalled() {
		fmt.Println("capture broker task is not installed")
		return nil
	}
	_, _ = runSchtasks("/End", "/TN", captureBrokerTaskName)
	if output, err := runSchtasks("/Delete", "/TN", captureBrokerTaskName, "/F"); err != nil {
		return fmt.Errorf("delete capture broker task: %w: %s", err, strings.TrimSpace(string(output)))
	}
	fmt.Println("capture broker task removed")
	return nil
}

func captureBrokerTaskInstalled() bool {
	_, err := runSchtasks("/Query", "/TN", captureBrokerTaskName)
	return err == nil
}

func runSchtasks(args ...string) ([]byte, error) {
	command := exec.Command("schtasks.exe", args...)
	command.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	return command.CombinedOutput()
}

func printCaptureBrokerUsage(w interface{ Write([]byte) (int, error) }) {
	fmt.Fprint(w, `Usage:
  winpaste capture-broker install
  winpaste capture-broker uninstall
  winpaste capture-broker status

The optional capture broker is a hidden, capture-only WinPaste role started
with administrator rights at logon. When reachable, the ordinary-permission
CLI delegates captures of elevated windows to it and avoids another UAC prompt.

"install" and "uninstall" request elevation once.
`)
}
