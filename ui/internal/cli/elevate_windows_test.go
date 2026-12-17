package cli

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"
)

func TestShellExecuteInfoSize(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && unsafe.Sizeof(shellExecuteInfo{}) != 112 {
		t.Fatalf("SHELLEXECUTEINFOW size = %d, want 112", unsafe.Sizeof(shellExecuteInfo{}))
	}
}

func TestValidElevatedResultPath(t *testing.T) {
	file, err := os.CreateTemp("", "winpaste-capture-*.json")
	if err != nil {
		t.Fatal(err)
	}
	name := file.Name()
	_ = file.Close()
	defer os.Remove(name)

	if !validElevatedResultPath(name) {
		t.Fatalf("validElevatedResultPath(%q) = false, want true", name)
	}
	if validElevatedResultPath(filepath.Join(os.TempDir(), "other.json")) {
		t.Fatal("accepted a result path without the winpaste-capture prefix")
	}
	if validElevatedResultPath(`C:\Windows\winpaste-capture-x.json`) {
		t.Fatal("accepted a result path outside the temporary directory")
	}
}
