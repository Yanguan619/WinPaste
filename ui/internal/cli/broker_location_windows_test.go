package cli

import (
	"os"
	"testing"
)

func TestCaptureBrokerLocationRejectsUserWritableInstall(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if err := ensureCaptureBrokerExecutableProtected(exe); err == nil {
		t.Fatal("user-writable test executable location was accepted for a highest-privilege task")
	}
}

func TestTokenCanAccessUserWritableDirectory(t *testing.T) {
	allowed, err := tokenCanAccess(t.TempDir(), fileGenericWrite)
	if err != nil {
		t.Fatalf("tokenCanAccess: %v", err)
	}
	if !allowed {
		t.Fatal("current user was not recognized as able to modify its temp directory")
	}
}

func TestCaptureBrokerLocationAcceptsProtectedPathFromEnv(t *testing.T) {
	path := os.Getenv("WINPASTE_TEST_PROTECTED_EXE")
	if path == "" {
		t.Skip("WINPASTE_TEST_PROTECTED_EXE is not set")
	}
	if err := ensureCaptureBrokerExecutableProtected(path); err != nil {
		t.Fatalf("administrator-protected executable location was rejected: %v", err)
	}
}
