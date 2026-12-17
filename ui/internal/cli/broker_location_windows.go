package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	fileGenericRead    = windows.FILE_GENERIC_READ
	fileGenericWrite   = windows.FILE_GENERIC_WRITE
	fileGenericExecute = windows.FILE_GENERIC_EXECUTE
	fileGenericAll     = 0x001F01FF
	fileMutationAccess = fileGenericWrite | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER
)

var procAccessCheck = windows.NewLazySystemDLL("advapi32.dll").NewProc("AccessCheck")

type genericMapping struct {
	genericRead    uint32
	genericWrite   uint32
	genericExecute uint32
	genericAll     uint32
}

type privilegeSet struct {
	count      uint32
	control    uint32
	privileges [1]luidAndAttributes
}

type luidAndAttributes struct {
	luid       windows.LUID
	attributes uint32
}

func ensureCaptureBrokerExecutableProtected(path string) error {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve capture broker executable: %w", err)
	}
	checks := []struct {
		path     string
		access   uint32
		what     string
		required bool
	}{
		{absolute, fileMutationAccess, "WinPaste executable", true},
		{filepath.Dir(absolute), fileMutationAccess, "WinPaste install directory", true},
		{filepath.Dir(filepath.Dir(absolute)), fileMutationAccess, "parent install directory", false},
	}
	for _, check := range checks {
		if !check.required {
			if _, err := os.Stat(check.path); err != nil {
				continue
			}
		}
		allowed, err := tokenCanAccess(check.path, check.access)
		if err != nil {
			return fmt.Errorf("check %s permissions: %w", check.what, err)
		}
		if allowed {
			return fmt.Errorf(
				"refusing to create a highest-privilege logon task for a user-writable location: %s can modify %s; install WinPaste in an administrator-protected directory",
				check.what,
				absolute,
			)
		}
	}
	return nil
}

func tokenCanAccess(path string, desired uint32) (bool, error) {
	descriptor, err := windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|
			windows.GROUP_SECURITY_INFORMATION|
			windows.DACL_SECURITY_INFORMATION,
	)
	if err != nil {
		return false, fmt.Errorf("get security descriptor: %w", err)
	}
	absolute, err := descriptor.ToAbsolute()
	if err != nil {
		return false, fmt.Errorf("make security descriptor absolute: %w", err)
	}

	token, hasMediumToken, cleanup, err := mediumTokenForAccessCheck()
	if err != nil {
		return false, err
	}
	if !hasMediumToken {
		return false, nil
	}
	defer cleanup()

	mapping := genericMapping{
		genericRead:    fileGenericRead,
		genericWrite:   fileGenericWrite,
		genericExecute: fileGenericExecute,
		genericAll:     fileGenericAll,
	}
	var privileges privilegeSet
	privilegeBytes := uint32(unsafe.Sizeof(privileges))
	var granted uint32
	var accessStatus int32
	result, _, callErr := procAccessCheck.Call(
		uintptr(unsafe.Pointer(absolute)),
		uintptr(token),
		uintptr(desired),
		uintptr(unsafe.Pointer(&mapping)),
		uintptr(unsafe.Pointer(&privileges)),
		uintptr(unsafe.Pointer(&privilegeBytes)),
		uintptr(unsafe.Pointer(&granted)),
		uintptr(unsafe.Pointer(&accessStatus)),
	)
	if result == 0 {
		if callErr == nil || callErr == windows.ERROR_SUCCESS {
			callErr = windows.GetLastError()
		}
		return false, callErr
	}
	return accessStatus != 0, nil
}

func mediumTokenForAccessCheck() (windows.Token, bool, func(), error) {
	current := windows.GetCurrentProcessToken()
	if !current.IsElevated() {
		return current, true, func() {}, nil
	}

	var linked windows.Token
	var size uint32
	err := windows.GetTokenInformation(
		current,
		windows.TokenLinkedToken,
		(*byte)(unsafe.Pointer(&linked)),
		uint32(unsafe.Sizeof(linked)),
		&size,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_NO_SUCH_LOGON_SESSION) ||
			errors.Is(err, windows.ERROR_NOT_FOUND) ||
			errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return 0, false, func() {}, nil
		}
		return 0, false, func() {}, err
	}
	if linked == 0 {
		return 0, false, func() {}, nil
	}
	return linked, true, func() {
		_ = linked.Close()
	}, nil
}
