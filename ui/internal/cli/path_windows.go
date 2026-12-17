package cli

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var procSendMessageTimeoutW = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

func updateUserPath(dir string, add bool) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return fmt.Errorf("PATH directory is empty")
	}

	key, err := registry.OpenKey(
		registry.CURRENT_USER,
		`Environment`,
		registry.QUERY_VALUE|registry.SET_VALUE,
	)
	if err != nil {
		return fmt.Errorf("open user Environment key: %w", err)
	}
	defer key.Close()

	changed, err := updatePathValue(key, dir, add)
	if err != nil {
		return err
	}
	if changed {
		notifyEnvironmentChange()
	}
	return nil
}

func updatePathValue(key registry.Key, dir string, add bool) (bool, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return false, fmt.Errorf("PATH directory is empty")
	}

	raw, valueType, err := key.GetStringValue("Path")
	if err == registry.ErrNotExist {
		raw = ""
		valueType = registry.EXPAND_SZ
	} else if err != nil {
		return false, fmt.Errorf("read user PATH: %w", err)
	}

	var updated string
	if add {
		updated = addPathEntry(raw, dir)
	} else {
		updated = removePathEntry(raw, dir)
	}
	if updated == raw {
		return false, nil
	}

	if valueType == registry.EXPAND_SZ {
		err = key.SetExpandStringValue("Path", updated)
	} else {
		err = key.SetStringValue("Path", updated)
	}
	if err != nil {
		return false, fmt.Errorf("write user PATH: %w", err)
	}
	return true, nil
}

func notifyEnvironmentChange() {
	name, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	const (
		hwndBroadcast   = 0xFFFF
		wmSettingChange = 0x001A
		smtoAbortIfHung = 0x0002
		// The installer waits for this helper process. Do not let one
		// unresponsive top-level window hold the whole setup open for 5s.
		settingChangeTimeout = 500
	)
	procSendMessageTimeoutW.Call(
		hwndBroadcast,
		wmSettingChange,
		0,
		uintptr(unsafe.Pointer(name)),
		smtoAbortIfHung,
		settingChangeTimeout,
		0,
	)
}
