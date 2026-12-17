//go:build !noscreencapture

package rec

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
)

func TestFormatClock(t *testing.T) {
	if got := formatClock(75 * time.Second); got != "01:15" {
		t.Fatalf("formatClock = %q", got)
	}
}

func TestRevealArgsSelectsTheFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "录屏 2026-12-15 15-05-22.mp4")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	target, args := revealArgs(file)
	if target != "explorer.exe" || len(args) != 2 || args[0] != "/select," || args[1] != file {
		t.Fatalf("revealArgs = %q %v", target, args)
	}

	missing := filepath.Join(t.TempDir(), "gone.mp4")
	target, args = revealArgs(missing)
	if target != "explorer.exe" || len(args) != 1 || args[0] != filepath.Dir(missing) {
		t.Fatalf("revealArgs(missing) = %q %v", target, args)
	}
}

// export detaches the session from the bar so a new recording can start; the
// engine's saved message must still find it and close the "保存中…" state.
func TestSavedClosesSavingBar(t *testing.T) {
	m := New(func(proto.Msg) error { return nil })
	m.notify = nil
	s := &session{
		mgr:       m,
		clockSig:  ui.NewSignal("00:01"),
		stateSig:  ui.NewSignal(false),
		savingSig: ui.NewSignal(false),
		savedSig:  ui.NewSignal(false),
	}
	m.session = s
	m.export(s, "mp4", 1)
	if m.session != nil || m.saving != s {
		t.Fatalf("after export session=%v saving=%v", m.session, m.saving)
	}
	if !s.savingSig.Peek() {
		t.Fatal("saving state not set")
	}

	m.Saved(`C:\clips\录屏.mp4`)
	if m.saving != nil || m.session != nil {
		t.Fatalf("after saved session=%v saving=%v", m.session, m.saving)
	}
	if s.savingSig.Peek() || !s.savedSig.Peek() {
		t.Fatalf("saving=%v saved=%v", s.savingSig.Peek(), s.savedSig.Peek())
	}
	if got := s.clockSig.Peek(); got != "已保存" {
		t.Fatalf("clock = %q", got)
	}
}

func TestStartWaitsForPendingSave(t *testing.T) {
	m := New(func(proto.Msg) error { return nil })
	m.notify = nil
	m.saving = &session{mgr: m, savingSig: ui.NewSignal(true)}
	m.StartWith(StartOptions{Rect: image.Rect(0, 0, 100, 100)})
	if m.session != nil {
		t.Fatal("started a recording while the previous clip was still saving")
	}
}
