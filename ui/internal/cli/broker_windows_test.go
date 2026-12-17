package cli

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCaptureBrokerRoundTrip(t *testing.T) {
	var encoded bytes.Buffer
	imageData := image.NewRGBA(image.Rect(0, 0, 2, 2))
	imageData.SetRGBA(0, 0, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	if err := png.Encode(&encoded, imageData); err != nil {
		t.Fatalf("encode test image: %v", err)
	}
	wantPNG := encoded.Bytes()

	pipeName := fmt.Sprintf(
		`\\.\pipe\WinPaste.Capture.Test.%d.%d`,
		os.Getpid(),
		time.Now().UnixNano(),
	)
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- serveCaptureBrokerPipe(pipeName, func(process string) ([]byte, int, int, bool, error) {
			if process != "probe.exe" {
				return nil, 0, 0, false, fmt.Errorf("unexpected process %q", process)
			}
			return wantPNG, 2, 2, false, nil
		}, false)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		response, _, err := callCaptureBrokerPipe(pipeName, "ping", "", false)
		if err == nil && response.OK {
			break
		}
		select {
		case err := <-serverErr:
			t.Fatalf("serveCaptureBrokerPipe failed before accepting a connection: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("capture broker did not start: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	response, gotPNG, err := callCaptureBrokerPipe(pipeName, "capture", "probe.exe", false)
	if err != nil {
		t.Fatalf("capture request failed: %v", err)
	}
	if !response.OK {
		t.Fatalf("capture response failed: %q", response.Error)
	}
	if response.Width != 2 || response.Height != 2 || response.ImageBytes != len(wantPNG) {
		t.Fatalf("capture response = %+v, want 2x2 and %d image bytes", response, len(wantPNG))
	}
	if !bytes.Equal(gotPNG, wantPNG) {
		t.Fatal("capture broker returned different PNG bytes")
	}
	output := t.TempDir() + `\broker-capture.png`
	result, err := captureProcessViaBrokerPipe(pipeName, captureOptions{
		Process: "probe.exe",
		Output:  output,
	}, false)
	if err != nil {
		t.Fatalf("captureProcessViaBrokerPipe: %v", err)
	}
	if result.Path != output || result.Width != 2 || result.Height != 2 || result.Black {
		t.Fatalf("captureProcessViaBrokerPipe result = %+v", result)
	}
	written, err := os.ReadFile(output)
	if err != nil {
		t.Fatalf("read broker output: %v", err)
	}
	if !bytes.Equal(written, wantPNG) {
		t.Fatal("broker client wrote different PNG bytes")
	}

	response, gotPNG, err = callCaptureBrokerPipe(pipeName, "unsupported", "", false)
	if err != nil {
		t.Fatalf("unsupported-action request failed: %v", err)
	}
	if response.OK || response.Error == "" || len(gotPNG) != 0 {
		t.Fatalf("unsupported-action response = %+v, bytes=%d", response, len(gotPNG))
	}
}

func TestSameExecutablePath(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if !sameExecutablePath(exe, exe) {
		t.Fatal("same executable path was rejected")
	}
	if sameExecutablePath(exe, exe+".other") {
		t.Fatal("different executable path was accepted")
	}
}

func TestCaptureBrokerRejectsSecondServer(t *testing.T) {
	pipeName := fmt.Sprintf(
		`\\.\pipe\WinPaste.Capture.Single.%d.%d`,
		os.Getpid(),
		time.Now().UnixNano(),
	)
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- serveCaptureBrokerPipe(pipeName, captureProcessPNG, false)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		_, _, err := callCaptureBrokerPipe(pipeName, "ping", "", false)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("first capture broker did not start: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	err := serveCaptureBrokerPipe(pipeName, captureProcessPNG, false)
	if !errors.Is(err, ErrCaptureBrokerAlreadyRunning) {
		t.Fatalf("second server error = %v, want ErrCaptureBrokerAlreadyRunning", err)
	}
}

func TestCaptureBrokerCapturesWindowFromEnv(t *testing.T) {
	process := os.Getenv("WINPASTE_TEST_CAPTURE_PROCESS")
	if process == "" {
		t.Skip("WINPASTE_TEST_CAPTURE_PROCESS is not set")
	}
	pipeName := fmt.Sprintf(
		`\\.\pipe\WinPaste.Capture.Integration.%d.%d`,
		os.Getpid(),
		time.Now().UnixNano(),
	)
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- serveCaptureBrokerPipe(pipeName, captureProcessPNG, false)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		_, _, err := callCaptureBrokerPipe(pipeName, "ping", "", false)
		if err == nil {
			break
		}
		select {
		case err := <-serverErr:
			t.Fatalf("capture broker failed: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("capture broker did not start: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	output := os.Getenv("WINPASTE_TEST_CAPTURE_OUTPUT")
	if output == "" {
		output = filepath.Join(t.TempDir(), "broker-window.png")
	}
	result, err := captureProcessViaBrokerPipe(pipeName, captureOptions{
		Process: process,
		Output:  output,
	}, false)
	if err != nil {
		t.Fatalf("capture through broker: %v", err)
	}
	if result.Width <= 0 || result.Height <= 0 || result.Black {
		t.Fatalf("capture result = %+v", result)
	}
	file, err := os.Open(output)
	if err != nil {
		t.Fatalf("open broker output: %v", err)
	}
	defer file.Close()
	config, err := png.DecodeConfig(file)
	if err != nil {
		t.Fatalf("decode broker output: %v", err)
	}
	if config.Width != result.Width || config.Height != result.Height {
		t.Fatalf("PNG is %dx%d, result says %dx%d", config.Width, config.Height, result.Width, result.Height)
	}
}
