package cli

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	brokerProtocolVersion = 1
	brokerPipePrefix      = `\\.\pipe\WinPaste.Capture.`
	brokerMaxRequest      = 16 << 10
	brokerMaxMetadata     = 64 << 10
	brokerMaxImage        = 256 << 20
	brokerCallTimeout     = 20 * time.Second

	pipeAccessDuplex        = 0x00000003
	pipeFileFirstInstance   = 0x00080000
	pipeRejectRemoteClients = 0x00000008
)

var (
	errBrokerUnavailable           = errors.New("capture broker unavailable")
	ErrCaptureBrokerAlreadyRunning = errors.New("capture broker already running")
)

type brokerRequest struct {
	Version int    `json:"version"`
	Action  string `json:"action"`
	Process string `json:"process,omitempty"`
}

type brokerResponse struct {
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	Black      bool   `json:"black,omitempty"`
	ImageBytes int    `json:"image_bytes,omitempty"`
}

type captureBrokerFunc func(process string) (data []byte, width, height int, black bool, err error)

type namedPipeProcess struct {
	sid      string
	session  uint32
	elevated bool
	image    string
}

func runCaptureBroker(args []string) int {
	if len(args) != 0 || !windows.GetCurrentProcessToken().IsElevated() {
		return 2
	}
	if err := ServeCaptureBroker(); err != nil && !errors.Is(err, ErrCaptureBrokerAlreadyRunning) {
		return 1
	}
	return 0
}

// ServeCaptureBroker exposes the narrow capture-only named pipe. The caller
// must already be running with an elevated token.
func ServeCaptureBroker() error {
	return serveCaptureBroker(captureProcessPNG)
}

func serveCaptureBroker(capture captureBrokerFunc) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("capture broker requires administrator privileges")
	}
	name, err := captureBrokerPipeName()
	if err != nil {
		return err
	}
	return serveCaptureBrokerPipe(name, capture, true)
}

func serveCaptureBrokerPipe(name string, capture captureBrokerFunc, requireElevated bool) error {
	userSID, _, err := currentProcessIdentity()
	if err != nil {
		return err
	}
	descriptor, err := windows.SecurityDescriptorFromString(
		"D:P(A;;GA;;;" + userSID + ")(A;;GA;;;SY)",
	)
	if err != nil {
		return fmt.Errorf("build broker pipe security descriptor: %w", err)
	}
	security := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: descriptor,
		InheritHandle:      0,
	}
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	pipe, err := windows.CreateNamedPipe(
		namePtr,
		pipeAccessDuplex|pipeFileFirstInstance,
		0|pipeRejectRemoteClients,
		1,
		64<<10,
		64<<10,
		0,
		&security,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
			errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return fmt.Errorf("%w: %v", ErrCaptureBrokerAlreadyRunning, err)
		}
		return fmt.Errorf("create capture broker pipe: %w", err)
	}
	defer windows.CloseHandle(pipe)

	for {
		err := windows.ConnectNamedPipe(pipe, nil)
		if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			return fmt.Errorf("accept capture broker client: %w", err)
		}

		if err := verifyCaptureBrokerClient(pipe, requireElevated); err != nil {
			_ = windows.DisconnectNamedPipe(pipe)
			continue
		}
		handleBrokerConnection(pipe, capture)
		_ = windows.FlushFileBuffers(pipe)
		_ = windows.DisconnectNamedPipe(pipe)
	}
}

func handleBrokerConnection(pipe windows.Handle, capture captureBrokerFunc) {
	payload, err := readPipeFrame(pipe, brokerMaxRequest)
	if err != nil {
		_ = writeBrokerResponse(pipe, brokerResponse{}, nil)
		return
	}
	var request brokerRequest
	if err := json.Unmarshal(payload, &request); err != nil || request.Version != brokerProtocolVersion {
		_ = writeBrokerResponse(pipe, brokerResponse{Error: "invalid capture broker request"}, nil)
		return
	}

	switch request.Action {
	case "ping":
		_ = writeBrokerResponse(pipe, brokerResponse{OK: true}, nil)
	case "capture":
		if strings.TrimSpace(request.Process) == "" || len(request.Process) > 1024 {
			_ = writeBrokerResponse(pipe, brokerResponse{Error: "invalid process name"}, nil)
			return
		}
		data, width, height, black, err := capture(request.Process)
		if err != nil {
			_ = writeBrokerResponse(pipe, brokerResponse{Error: err.Error()}, nil)
			return
		}
		if len(data) == 0 || len(data) > brokerMaxImage {
			_ = writeBrokerResponse(pipe, brokerResponse{Error: "captured image is too large"}, nil)
			return
		}
		_ = writeBrokerResponse(pipe, brokerResponse{
			OK:         true,
			Width:      width,
			Height:     height,
			Black:      black,
			ImageBytes: len(data),
		}, data)
	default:
		_ = writeBrokerResponse(pipe, brokerResponse{Error: "unsupported capture broker action"}, nil)
	}
}

func captureProcessViaBroker(opts captureOptions) (captureResult, error) {
	name, err := captureBrokerPipeName()
	if err != nil {
		return captureResult{}, fmt.Errorf("%w: %v", errBrokerUnavailable, err)
	}
	return captureProcessViaBrokerPipe(name, opts, true)
}

func captureProcessViaBrokerPipe(pipeName string, opts captureOptions, requireElevated bool) (captureResult, error) {
	response, data, err := callCaptureBrokerPipe(pipeName, "capture", opts.Process, requireElevated)
	if err != nil {
		return captureResult{}, err
	}
	if !response.OK {
		if response.Error == "" {
			response.Error = "capture broker failed"
		}
		return captureResult{}, errors.New(response.Error)
	}
	if response.ImageBytes != len(data) || len(data) == 0 {
		return captureResult{}, errors.New("capture broker returned an invalid image")
	}

	outputPath, err := filepath.Abs(opts.Output)
	if err != nil {
		return captureResult{}, fmt.Errorf("resolve output path: %w", err)
	}
	if err := writeCaptureBytes(outputPath, data); err != nil {
		return captureResult{}, err
	}
	return captureResult{
		Path:   outputPath,
		Width:  response.Width,
		Height: response.Height,
		Black:  response.Black,
	}, nil
}

func pingCaptureBroker() error {
	response, _, err := callCaptureBroker("ping", "", true)
	if err != nil {
		return err
	}
	if !response.OK {
		return errors.New(response.Error)
	}
	return nil
}

func callCaptureBroker(action, process string, requireElevated bool) (brokerResponse, []byte, error) {
	name, err := captureBrokerPipeName()
	if err != nil {
		return brokerResponse{}, nil, fmt.Errorf("%w: %v", errBrokerUnavailable, err)
	}
	return callCaptureBrokerPipe(name, action, process, requireElevated)
}

func callCaptureBrokerPipe(pipeName, action, process string, requireElevated bool) (brokerResponse, []byte, error) {
	pipe, err := openCaptureBrokerPipe(pipeName)
	if err != nil {
		return brokerResponse{}, nil, err
	}

	type callResult struct {
		response brokerResponse
		data     []byte
		err      error
	}
	done := make(chan callResult, 1)
	go func() {
		defer windows.CloseHandle(pipe)
		if err := verifyCaptureBrokerServer(pipe, requireElevated); err != nil {
			done <- callResult{err: err}
			return
		}
		request, err := json.Marshal(brokerRequest{
			Version: brokerProtocolVersion,
			Action:  action,
			Process: process,
		})
		if err != nil {
			done <- callResult{err: err}
			return
		}
		if err := writePipeFrame(pipe, request); err != nil {
			done <- callResult{err: fmt.Errorf("%w: send request: %v", errBrokerUnavailable, err)}
			return
		}
		metadata, err := readPipeFrame(pipe, brokerMaxMetadata)
		if err != nil {
			done <- callResult{err: fmt.Errorf("%w: read response: %v", errBrokerUnavailable, err)}
			return
		}
		var response brokerResponse
		if err := json.Unmarshal(metadata, &response); err != nil {
			done <- callResult{err: fmt.Errorf("%w: decode response: %v", errBrokerUnavailable, err)}
			return
		}
		var data []byte
		if response.ImageBytes > 0 {
			if response.ImageBytes > brokerMaxImage {
				done <- callResult{err: errors.New("capture broker returned an oversized image")}
				return
			}
			data = make([]byte, response.ImageBytes)
			if err := readPipeExact(pipe, data); err != nil {
				done <- callResult{err: fmt.Errorf("%w: read image: %v", errBrokerUnavailable, err)}
				return
			}
		}
		done <- callResult{response: response, data: data}
	}()

	timer := time.NewTimer(brokerCallTimeout)
	defer timer.Stop()
	select {
	case result := <-done:
		return result.response, result.data, result.err
	case <-timer.C:
		_ = windows.CloseHandle(pipe)
		return brokerResponse{}, nil, fmt.Errorf("%w: request timed out", errBrokerUnavailable)
	}
}

func openCaptureBrokerPipe(name string) (windows.Handle, error) {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", errBrokerUnavailable, err)
	}
	busyDeadline := time.Now().Add(5 * time.Second)
	missingDeadline := time.Now().Add(250 * time.Millisecond)
	for {
		pipe, err := windows.CreateFile(
			namePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			0,
			0,
		)
		if err == nil {
			return pipe, nil
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) &&
			!errors.Is(err, windows.ERROR_PIPE_NOT_CONNECTED) &&
			!errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return 0, fmt.Errorf("%w: open pipe: %v", errBrokerUnavailable, err)
		}
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) && time.Now().After(missingDeadline) {
			return 0, fmt.Errorf("%w: %v", errBrokerUnavailable, err)
		}
		if time.Now().After(busyDeadline) {
			return 0, fmt.Errorf("%w: %v", errBrokerUnavailable, err)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func captureBrokerPipeName() (string, error) {
	sid, session, err := currentProcessIdentity()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%s.%d", brokerPipePrefix, sid, session), nil
}

func currentProcessIdentity() (sid string, session uint32, err error) {
	info, err := processIdentity(uint32(os.Getpid()))
	if err != nil {
		return "", 0, err
	}
	return info.sid, info.session, nil
}

func processIdentity(pid uint32) (namedPipeProcess, error) {
	process, err := windows.OpenProcess(
		windows.PROCESS_QUERY_LIMITED_INFORMATION,
		false,
		pid,
	)
	if err != nil {
		return namedPipeProcess{}, fmt.Errorf("open process %d: %w", pid, err)
	}
	defer windows.CloseHandle(process)

	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return namedPipeProcess{}, fmt.Errorf("open process token %d: %w", pid, err)
	}
	defer token.Close()

	user, err := token.GetTokenUser()
	if err != nil {
		return namedPipeProcess{}, fmt.Errorf("query process user %d: %w", pid, err)
	}
	var session uint32
	if err := windows.ProcessIdToSessionId(pid, &session); err != nil {
		return namedPipeProcess{}, fmt.Errorf("query process session %d: %w", pid, err)
	}
	image, err := processImagePath(process)
	if err != nil {
		return namedPipeProcess{}, fmt.Errorf("query process image %d: %w", pid, err)
	}
	return namedPipeProcess{
		sid:      user.User.Sid.String(),
		session:  session,
		elevated: token.IsElevated(),
		image:    image,
	}, nil
}

func processImagePath(process windows.Handle) (string, error) {
	buffer := make([]uint16, 32768)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(process, 0, &buffer[0], &size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buffer[:size]), nil
}

func verifyCaptureBrokerClient(pipe windows.Handle, requireElevated bool) error {
	var pid uint32
	if err := windows.GetNamedPipeClientProcessId(pipe, &pid); err != nil {
		return err
	}
	return verifyPipePeer(pid, requireElevated, false)
}

func verifyCaptureBrokerServer(pipe windows.Handle, requireElevated bool) error {
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(pipe, &pid); err != nil {
		return fmt.Errorf("%w: identify broker: %v", errBrokerUnavailable, err)
	}
	if err := verifyPipePeer(pid, requireElevated, true); err != nil {
		return fmt.Errorf("%w: %v", errBrokerUnavailable, err)
	}
	return nil
}

func verifyPipePeer(pid uint32, requireElevated, requireServer bool) error {
	peer, err := processIdentity(pid)
	if err != nil {
		return err
	}
	current, err := processIdentity(uint32(os.Getpid()))
	if err != nil {
		return err
	}
	if peer.sid != current.sid || peer.session != current.session {
		return errors.New("pipe peer belongs to a different user or session")
	}
	if requireElevated && !peer.elevated {
		if requireServer {
			return errors.New("capture broker is not running as administrator")
		}
		return errors.New("capture broker client is not running as administrator")
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve current executable: %w", err)
	}
	if !sameExecutablePath(exe, peer.image) {
		return errors.New("pipe peer is not the same WinPaste executable")
	}
	return nil
}

func sameExecutablePath(left, right string) bool {
	left, leftErr := filepath.Abs(left)
	right, rightErr := filepath.Abs(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(left); err == nil {
		left = resolved
	}
	if resolved, err := filepath.EvalSymlinks(right); err == nil {
		right = resolved
	}
	return strings.EqualFold(filepath.Clean(left), filepath.Clean(right))
}

func writePipeFrame(pipe windows.Handle, payload []byte) error {
	if len(payload) > brokerMaxRequest {
		return errors.New("pipe request is too large")
	}
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(payload)))
	if err := writePipeExact(pipe, length[:]); err != nil {
		return err
	}
	return writePipeExact(pipe, payload)
}

func readPipeFrame(pipe windows.Handle, limit int) ([]byte, error) {
	var length [4]byte
	if err := readPipeExact(pipe, length[:]); err != nil {
		return nil, err
	}
	size := int(binary.BigEndian.Uint32(length[:]))
	if size <= 0 || size > limit {
		return nil, fmt.Errorf("invalid pipe frame size %d", size)
	}
	payload := make([]byte, size)
	if err := readPipeExact(pipe, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func writeBrokerResponse(pipe windows.Handle, response brokerResponse, image []byte) error {
	if len(image) > brokerMaxImage {
		return errors.New("response image is too large")
	}
	metadata, err := json.Marshal(response)
	if err != nil {
		return err
	}
	if len(metadata) > brokerMaxMetadata {
		return errors.New("response metadata is too large")
	}
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(metadata)))
	if err := writePipeExact(pipe, length[:]); err != nil {
		return err
	}
	if err := writePipeExact(pipe, metadata); err != nil {
		return err
	}
	if len(image) > 0 {
		return writePipeExact(pipe, image)
	}
	return nil
}

func readPipeExact(pipe windows.Handle, buf []byte) error {
	for len(buf) > 0 {
		var read uint32
		if err := windows.ReadFile(pipe, buf, &read, nil); err != nil {
			return err
		}
		if read == 0 {
			return io.ErrUnexpectedEOF
		}
		buf = buf[read:]
	}
	return nil
}

func writePipeExact(pipe windows.Handle, buf []byte) error {
	for len(buf) > 0 {
		var written uint32
		if err := windows.WriteFile(pipe, buf, &written, nil); err != nil {
			return err
		}
		if written == 0 {
			return io.ErrShortWrite
		}
		buf = buf[written:]
	}
	return nil
}
