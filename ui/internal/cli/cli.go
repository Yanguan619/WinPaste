package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const defaultCaptureOutput = "shot.png"

type captureOptions struct {
	Process string
	Output  string
}

type captureResult struct {
	Path   string
	Width  int
	Height int
	Black  bool
}

var errCaptureHelp = errors.New("capture help")
var errElevationRequired = errors.New("elevation required")

// Main handles command-line invocations before the GUI host initializes.
// handled is false for the normal no-argument or GUI-flag startup path.
func Main(args []string) (handled bool, code int) {
	if len(args) == 0 {
		return false, 0
	}

	switch args[0] {
	case "capture":
		attachConsole()
		opts, err := parseCaptureArgs(args[1:])
		if errors.Is(err, errCaptureHelp) {
			printCaptureUsage(os.Stdout)
			return true, 0
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "winpaste: %v\n\n", err)
			printCaptureUsage(os.Stderr)
			return true, 2
		}
		return true, runCapture(opts)
	case "help":
		attachConsole()
		if len(args) > 1 && args[1] == "capture" {
			printCaptureUsage(os.Stdout)
		} else if len(args) > 1 && args[1] == "capture-broker" {
			printCaptureBrokerUsage(os.Stdout)
		} else {
			printUsage(os.Stdout)
		}
		return true, 0
	case "-h", "--help":
		attachConsole()
		printUsage(os.Stdout)
		return true, 0
	case "_install-path":
		return true, runInternalPath(args[1:], true)
	case "_uninstall-path":
		return true, runInternalPath(args[1:], false)
	case "_capture-elevated":
		return true, runElevatedCapture(args[1:])
	case "_capture-broker":
		return true, runCaptureBroker(args[1:])
	case "_capture-broker-install":
		return true, runCaptureBrokerTaskElevated(false)
	case "_capture-broker-uninstall":
		return true, runCaptureBrokerTaskElevated(true)
	case "capture-broker":
		attachConsole()
		return true, runCaptureBrokerControl(args[1:])
	}

	if strings.HasPrefix(args[0], "-") {
		return false, 0
	}
	attachConsole()
	fmt.Fprintf(os.Stderr, "winpaste: unknown command %q\n\n", args[0])
	printUsage(os.Stderr)
	return true, 2
}

func runCapture(opts captureOptions) int {
	result, err := captureProcess(opts.Process, opts.Output)
	if errors.Is(err, errElevationRequired) {
		result, err = captureProcessViaBroker(opts)
		if errors.Is(err, errBrokerUnavailable) {
			result, err = captureProcessElevated(opts)
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "winpaste: %v\n", err)
		return 1
	}
	fmt.Fprintln(os.Stdout, result.Path)
	if result.Black {
		fmt.Fprintln(os.Stderr, "winpaste: warning: captured image is entirely black; the window may be minimized or not rendering")
	}
	return 0
}

func parseCaptureArgs(args []string) (captureOptions, error) {
	opts := captureOptions{Output: defaultCaptureOutput}
	positionals := make([]string, 0, 1)

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			return opts, errCaptureHelp
		case arg == "--":
			positionals = append(positionals, args[i+1:]...)
			i = len(args)
		case arg == "-o" || arg == "--output":
			if i+1 >= len(args) {
				return opts, fmt.Errorf("option %s requires a file path", arg)
			}
			i++
			opts.Output = args[i]
		case strings.HasPrefix(arg, "--output="):
			opts.Output = strings.TrimPrefix(arg, "--output=")
		case strings.HasPrefix(arg, "-o="):
			opts.Output = strings.TrimPrefix(arg, "-o=")
		case strings.HasPrefix(arg, "-"):
			return opts, fmt.Errorf("unknown option %s", arg)
		default:
			positionals = append(positionals, arg)
		}
	}

	if strings.TrimSpace(opts.Output) == "" {
		return opts, errors.New("output path cannot be empty")
	}
	if len(positionals) == 0 {
		return opts, errors.New("capture requires a process name")
	}
	if len(positionals) > 1 {
		return opts, fmt.Errorf("capture accepts one process name, got %d", len(positionals))
	}
	opts.Process = strings.TrimSpace(positionals[0])
	if opts.Process == "" {
		return opts, errors.New("process name cannot be empty")
	}
	return opts, nil
}

func runInternalPath(args []string, add bool) int {
	if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
		return 2
	}
	if err := updateUserPath(args[0], add); err != nil {
		return 1
	}
	return 0
}

func printUsage(w io.Writer) {
	io.WriteString(w, `WinPaste

Usage:
  winpaste capture <process> [--output <file>]
  winpaste capture [--output <file>] <process>

Commands:
  capture          Capture the main top-level window of a running process to PNG
  capture-broker   Install, remove, or inspect the optional elevated helper
  help             Show this help

Run "winpaste capture --help" or "winpaste capture-broker --help" for options.
`)
}

func printCaptureUsage(w io.Writer) {
	io.WriteString(w, `Usage:
  winpaste capture <process> [--output <file>]
  winpaste capture [--output <file>] <process>

Options:
  -o, --output <file>    Output PNG path (default: shot.png)
  -h, --help             Show this help

Examples:
  winpaste capture geek.exe --output shot.png
  winpaste capture geek -o shots/geek.png
  winpaste capture --output shot.png geek.exe

The process name is case-insensitive and may omit ".exe". The target window
does not need to be active or on top. On success, the saved absolute path is
written to standard output. If the target runs elevated and the optional
capture broker is installed, the CLI uses it instead of showing another UAC
prompt.
`)
}
