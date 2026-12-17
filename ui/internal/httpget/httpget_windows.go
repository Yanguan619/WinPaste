// Package httpget performs HTTPS requests through Windows WinINet.
//
// WinPaste only needs two one-shot operations (the GitHub release JSON and an
// installer download). Using the OS network stack avoids linking Go's complete
// HTTP/TLS implementation into the tray executable.
package httpget

import (
	"errors"
	"fmt"
	"io"
	"syscall"
	"time"
	"unsafe"
)

const (
	internetOpenTypePreconfig    = 0
	internetFlagReload           = 0x80000000
	internetFlagNoCacheWrite     = 0x04000000
	internetFlagNoCookies        = 0x00080000
	internetFlagNoUI             = 0x00000200
	internetFlagPragmaNoCache    = 0x00000100
	internetOptionConnectTimeout = 2
	internetOptionSendTimeout    = 5
	internetOptionReceiveTimeout = 6
	httpQueryStatusCode          = 19
	httpQueryFlagNumber          = 0x20000000
	openFlags                    = internetFlagReload | internetFlagNoCacheWrite | internetFlagNoCookies | internetFlagNoUI | internetFlagPragmaNoCache
)

var (
	wininet              = syscall.NewLazyDLL("wininet.dll")
	procInternetOpenW    = wininet.NewProc("InternetOpenW")
	procInternetOpenURLW = wininet.NewProc("InternetOpenUrlW")
	procInternetClose    = wininet.NewProc("InternetCloseHandle")
	procInternetSetOptW  = wininet.NewProc("InternetSetOptionW")
	procInternetReadFile = wininet.NewProc("InternetReadFile")
	procHTTPQueryInfoW   = wininet.NewProc("HttpQueryInfoW")
)

// Get fetches a small response body. maxBytes prevents a redirect or hostile
// endpoint from making the tray process buffer an unbounded response.
func Get(url string, timeout time.Duration, maxBytes int64) ([]byte, int, error) {
	resp, status, cleanup, err := open(url, timeout)
	if err != nil {
		return nil, 0, err
	}
	defer cleanup()

	var body []byte
	buf := make([]byte, 32*1024)
	for {
		n, readErr := read(resp, buf)
		if n > 0 {
			if int64(len(body))+int64(n) > maxBytes {
				return nil, status, fmt.Errorf("response exceeds %d bytes", maxBytes)
			}
			body = append(body, buf[:n]...)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return body, status, nil
			}
			return nil, status, readErr
		}
	}
}

// Download streams a response to w and returns its HTTP status.
func Download(url string, w io.Writer, timeout time.Duration) (int, error) {
	resp, status, cleanup, err := open(url, timeout)
	if err != nil {
		return 0, err
	}
	defer cleanup()
	if status != 200 {
		return status, nil
	}

	buf := make([]byte, 32*1024)
	for {
		n, readErr := read(resp, buf)
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil {
				return status, err
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return status, nil
			}
			return status, readErr
		}
	}
}

func open(url string, timeout time.Duration) (uintptr, int, func(), error) {
	agent, err := syscall.UTF16PtrFromString("WinPaste/1.0")
	if err != nil {
		return 0, 0, nil, err
	}
	session, _, callErr := procInternetOpenW.Call(
		uintptr(unsafe.Pointer(agent)),
		internetOpenTypePreconfig,
		0,
		0,
		0,
	)
	if session == 0 {
		return 0, 0, nil, callError("InternetOpenW", callErr)
	}
	closeSession := func() { _, _, _ = procInternetClose.Call(session) }

	if timeout > 0 {
		ms := uint32(timeout / time.Millisecond)
		for _, option := range []uintptr{
			internetOptionConnectTimeout,
			internetOptionSendTimeout,
			internetOptionReceiveTimeout,
		} {
			_, _, _ = procInternetSetOptW.Call(
				session,
				option,
				uintptr(unsafe.Pointer(&ms)),
				unsafe.Sizeof(ms),
			)
		}
	}

	target, err := syscall.UTF16PtrFromString(url)
	if err != nil {
		closeSession()
		return 0, 0, nil, err
	}
	request, _, callErr := procInternetOpenURLW.Call(
		session,
		uintptr(unsafe.Pointer(target)),
		0,
		0,
		openFlags,
		0,
	)
	if request == 0 {
		closeSession()
		return 0, 0, nil, callError("InternetOpenUrlW", callErr)
	}
	cleanup := func() {
		_, _, _ = procInternetClose.Call(request)
		closeSession()
	}

	status := uint32(0)
	size := uint32(unsafe.Sizeof(status))
	ok, _, callErr := procHTTPQueryInfoW.Call(
		request,
		httpQueryStatusCode|httpQueryFlagNumber,
		uintptr(unsafe.Pointer(&status)),
		uintptr(unsafe.Pointer(&size)),
		0,
	)
	if ok == 0 {
		cleanup()
		return 0, 0, nil, callError("HttpQueryInfoW", callErr)
	}
	return request, int(status), cleanup, nil
}

func read(handle uintptr, buf []byte) (int, error) {
	var n uint32
	ok, _, callErr := procInternetReadFile.Call(
		handle,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&n)),
	)
	if ok == 0 {
		return 0, callError("InternetReadFile", callErr)
	}
	if n == 0 {
		return 0, io.EOF
	}
	return int(n), nil
}

func callError(name string, err error) error {
	if errno, ok := err.(syscall.Errno); ok && errno == 0 {
		return fmt.Errorf("%s failed", name)
	}
	return fmt.Errorf("%s: %w", name, err)
}
