package cli

import (
	"testing"

	"golang.org/x/sys/windows/registry"
)

func TestUpdatePathValue(t *testing.T) {
	const keyPath = `Software\WinPasteCliTest`
	_ = registry.DeleteKey(registry.CURRENT_USER, keyPath)
	key, _, err := registry.CreateKey(
		registry.CURRENT_USER,
		keyPath,
		registry.QUERY_VALUE|registry.SET_VALUE,
	)
	if err != nil {
		t.Fatalf("create test registry key: %v", err)
	}
	defer func() {
		_ = key.Close()
		_ = registry.DeleteKey(registry.CURRENT_USER, keyPath)
	}()

	const (
		original = `%SystemRoot%;C:\Tools`
		dir      = `C:\Users\me\AppData\Local\Programs\WinPaste\bin`
	)
	if err := key.SetExpandStringValue("Path", original); err != nil {
		t.Fatalf("seed Path: %v", err)
	}

	changed, err := updatePathValue(key, dir, true)
	if err != nil || !changed {
		t.Fatalf("updatePathValue(add) = %v, %v; want true, nil", changed, err)
	}
	got, valueType, err := key.GetStringValue("Path")
	if err != nil {
		t.Fatalf("read Path: %v", err)
	}
	want := original + ";" + dir
	if got != want {
		t.Fatalf("Path after add = %q, want %q", got, want)
	}
	if valueType != registry.EXPAND_SZ {
		t.Fatalf("Path type = %d, want REG_EXPAND_SZ", valueType)
	}

	changed, err = updatePathValue(key, dir, true)
	if err != nil || changed {
		t.Fatalf("duplicate add = %v, %v; want false, nil", changed, err)
	}

	changed, err = updatePathValue(key, dir, false)
	if err != nil || !changed {
		t.Fatalf("updatePathValue(remove) = %v, %v; want true, nil", changed, err)
	}
	got, _, err = key.GetStringValue("Path")
	if err != nil {
		t.Fatalf("read Path after remove: %v", err)
	}
	if got != original {
		t.Fatalf("Path after remove = %q, want %q", got, original)
	}
}
