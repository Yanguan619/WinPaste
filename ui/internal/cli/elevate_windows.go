package cli

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	seeMaskNoCloseProcess = 0x00000040
	seeMaskFlagNoUI       = 0x00000400
)

var procShellExecuteExW = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

type elevatedCaptureJob struct {
	Process string `json:"process"`
	Output  string `json:"output"`
	Result  string `json:"result"`
}

type elevatedCaptureResult struct {
	OK    bool   `json:"ok"`
	Path  string `json:"path"`
	Black bool   `json:"black"`
	Error string `json:"error"`
}

type shellExecuteInfo struct {
	size          uint32
	mask          uint32
	hwnd          windows.HWND
	verb          *uint16
	file          *uint16
	parameters    *uint16
	directory     *uint16
	show          int32
	instApp       uintptr
	idList        uintptr
	class         *uint16
	hkeyClass     uintptr
	hotKey        uint32
	iconOrMonitor uintptr
	hProcess      windows.Handle
}

func captureProcessElevated(opts captureOptions) (captureResult, error) {
	outputPath, err := filepath.Abs(opts.Output)
	if err != nil {
		return captureResult{}, fmt.Errorf("resolve output path: %w", err)
	}
	exePath, err := os.Executable()
	if err != nil {
		return captureResult{}, fmt.Errorf("resolve executable path: %w", err)
	}

	resultFile, err := os.CreateTemp("", "winpaste-capture-*.json")
	if err != nil {
		return captureResult{}, fmt.Errorf("create elevation result file: %w", err)
	}
	resultPath := resultFile.Name()
	if err := resultFile.Close(); err != nil {
		_ = os.Remove(resultPath)
		return captureResult{}, fmt.Errorf("close elevation result file: %w", err)
	}
	defer os.Remove(resultPath)

	job := elevatedCaptureJob{
		Process: opts.Process,
		Output:  outputPath,
		Result:  resultPath,
	}
	payload, err := json.Marshal(job)
	if err != nil {
		return captureResult{}, fmt.Errorf("encode elevation request: %w", err)
	}
	parameters := "_capture-elevated " + base64.RawURLEncoding.EncodeToString(payload)
	if err := shellExecuteRunAs(exePath, parameters); err != nil {
		return captureResult{}, err
	}

	data, err := os.ReadFile(resultPath)
	if err != nil {
		return captureResult{}, fmt.Errorf("read elevation result: %w", err)
	}
	if len(data) == 0 {
		return captureResult{}, errors.New("elevated capture produced no result")
	}
	var result elevatedCaptureResult
	if err := json.Unmarshal(data, &result); err != nil {
		return captureResult{}, fmt.Errorf("decode elevation result: %w", err)
	}
	if !result.OK {
		if result.Error != "" {
			return captureResult{}, errors.New(result.Error)
		}
		return captureResult{}, errors.New("elevated capture failed")
	}
	return captureResult{
		Path:  result.Path,
		Black: result.Black,
	}, nil
}

func runElevatedCapture(args []string) int {
	if len(args) != 1 || !windows.GetCurrentProcessToken().IsElevated() {
		return 2
	}
	payload, err := base64.RawURLEncoding.DecodeString(args[0])
	if err != nil {
		return 2
	}
	var job elevatedCaptureJob
	if err := json.Unmarshal(payload, &job); err != nil {
		return 2
	}
	if strings.TrimSpace(job.Process) == "" || strings.TrimSpace(job.Output) == "" || !validElevatedResultPath(job.Result) {
		return 2
	}

	var result elevatedCaptureResult
	captured, err := captureProcess(job.Process, job.Output)
	if err != nil {
		result.Error = err.Error()
	} else {
		result.OK = true
		result.Path = captured.Path
		result.Black = captured.Black
	}
	data, err := json.Marshal(result)
	if err != nil {
		return 1
	}
	if err := os.WriteFile(job.Result, data, 0o600); err != nil {
		return 1
	}
	if !result.OK {
		return 1
	}
	return 0
}

func validElevatedResultPath(path string) bool {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	name := strings.ToLower(filepath.Base(absolute))
	return strings.EqualFold(filepath.Dir(absolute), filepath.Clean(os.TempDir())) &&
		strings.HasPrefix(name, "winpaste-capture-") &&
		strings.HasSuffix(name, ".json")
}

func shellExecuteRunAs(exePath, parameters string) error {
	_, err := shellExecuteRunAsExit(exePath, parameters)
	return err
}

func shellExecuteRunAsExit(exePath, parameters string) (uint32, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	_ = windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	defer windows.CoUninitialize()

	verb, err := windows.UTF16PtrFromString("runas")
	if err != nil {
		return 0, err
	}
	file, err := windows.UTF16PtrFromString(exePath)
	if err != nil {
		return 0, err
	}
	params, err := windows.UTF16PtrFromString(parameters)
	if err != nil {
		return 0, err
	}
	info := shellExecuteInfo{
		size:       uint32(unsafe.Sizeof(shellExecuteInfo{})),
		mask:       seeMaskNoCloseProcess | seeMaskFlagNoUI,
		verb:       verb,
		file:       file,
		parameters: params,
	}
	ok, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		if errors.Is(callErr, windows.ERROR_CANCELLED) {
			return 0, errors.New("administrator elevation was cancelled")
		}
		if callErr == syscall.Errno(0) {
			callErr = windows.GetLastError()
		}
		return 0, fmt.Errorf("request administrator elevation: %w", callErr)
	}
	if info.hProcess == 0 {
		return 0, errors.New("elevated process did not start")
	}
	defer windows.CloseHandle(info.hProcess)

	event, err := windows.WaitForSingleObject(info.hProcess, 0xFFFFFFFF)
	if err != nil {
		return 0, fmt.Errorf("wait for elevated process: %w", err)
	}
	if event != windows.WAIT_OBJECT_0 {
		return 0, fmt.Errorf("wait for elevated process: unexpected result %#x", event)
	}
	var exitCode uint32
	if err := windows.GetExitCodeProcess(info.hProcess, &exitCode); err != nil {
		return 0, fmt.Errorf("read elevated process exit code: %w", err)
	}
	return exitCode, nil
}
