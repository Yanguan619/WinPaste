//go:build !noscreencapture

// Package rec draws the floating recording control bar.
//
// Capture, H.264 encoding (Media Foundation), GIF/WebP transcoding and saving
// all run in the Rust engine. This package sends the selected physical
// rectangle and the pause / export / cancel actions over IPC, so no frame
// data crosses the link except the small annotation layer PNG.

package rec

import (
	"fmt"
	"image"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
)

const (
	// BarWidth and BarHeight are the control bar's size in DIPs.
	BarWidth  = 320
	BarHeight = 46
)

// Manager owns at most one control bar at a time.
type Manager struct {
	send func(proto.Msg) error
	// notify shows the "saved" toast; nil in tests.
	notify func(path string)

	mu        sync.Mutex
	session   *session
	saving    *session
	audioMode string
}

// StartOptions describes one recording. Rect is the physical selection;
// HWND != 0 asks the engine for window capture (WGC, then a window-bound
// region fallback). App and Title only feed the HUD.
type StartOptions struct {
	Rect       image.Rectangle
	HWND       uintptr
	App        string
	Title      string
	BarX, BarY int
	// Quick forces MP4 output and skips the "short clip -> GIF" rule.
	Quick bool
}

func New(send func(proto.Msg) error) *Manager {
	return &Manager{send: send, notify: notifySaved}
}

// Configure reads the recording settings pushed by the engine.
func (m *Manager) Configure(settings map[string]string) {
	mode := ""
	switch settings["app.rec_audio"] {
	case "system", "mic", "both":
		mode = settings["app.rec_audio"]
	}
	m.mu.Lock()
	m.audioMode = mode
	m.mu.Unlock()
}

// Recording reports whether a recording session is on screen.
func (m *Manager) Recording() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.session != nil && !m.session.stopped
}

// Saving reports whether a finished clip is still being written/transcoded.
// The record hotkey must not start a second session over it (StartWith
// refuses), so the caller shows a toast instead of failing silently.
func (m *Manager) Saving() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saving != nil
}

// SavingHint tells the user why a new recording did not start. A panel toast
// would be invisible here (the clipboard panel is down while recording), so it
// goes through the notification area like the saved-clip notice.
func (m *Manager) SavingHint() {
	if !m.Saving() {
		return
	}
	n := mygo.NewNotification(mygo.NotificationOptions{
		ID:    "rec-saving",
		Title: "录屏正在保存",
		Body:  "上一段录屏还在写入磁盘，完成后再开始新的录制",
	})
	if err := n.Show(); err != nil {
		log.Printf("rec: saving notification: %v", err)
	}
}

// Start begins recording rect (physical screen pixels). barX and barY are the
// control bar's top-left corner.
func (m *Manager) Start(rect image.Rectangle, barX, barY int) {
	m.StartWith(StartOptions{Rect: rect, BarX: barX, BarY: barY})
}

// StartWith is Start plus window binding and quick-record options.
func (m *Manager) StartWith(opt StartOptions) {
	rect := opt.Rect
	if rect.Dx() < 16 || rect.Dy() < 16 || rect.Dx() > 16384 || rect.Dy() > 16384 {
		log.Printf("rec: bad selection %v", rect)
		return
	}
	m.mu.Lock()
	if m.session != nil || m.saving != nil {
		m.mu.Unlock()
		return
	}
	s := &session{
		mgr:       m,
		started:   time.Now(),
		stopCh:    make(chan struct{}),
		clockSig:  ui.NewSignal("00:00"),
		stateSig:  ui.NewSignal(false),
		savingSig: ui.NewSignal(false),
		savedSig:  ui.NewSignal(false),
		app:       opt.App,
		title:     opt.Title,
		opt:       opt,
		barX:      opt.BarX,
		barY:      opt.BarY,
		rect:      rect,
	}
	audio := m.audioMode
	m.session = s
	m.mu.Unlock()

	msg := proto.Msg{
		T:           proto.TRecordStart,
		X:           rect.Min.X,
		Y:           rect.Min.Y,
		W:           rect.Dx(),
		H:           rect.Dy(),
		AppName:     opt.App,
		WindowTitle: opt.Title,
		CaptureMode: "region",
		AudioMode:   audio,
	}
	if opt.HWND != 0 {
		msg.WindowHwnd = strconv.FormatUint(uint64(opt.HWND), 10)
		msg.CaptureMode = "window"
	}
	if err := m.send(msg); err != nil {
		log.Printf("rec: start: %v", err)
		m.detach(s)
		_ = m.send(proto.Msg{T: "toast", Text: "录屏启动失败"})
		return
	}
	s.showBar(opt.BarX, opt.BarY)
	s.startClock()
}

// Started re-bases the clock on the engine's first captured frame, so the bar
// and the saved clip agree instead of drifting by the encoder warm-up time.
func (m *Manager) Started() {
	m.mu.Lock()
	s := m.session
	m.mu.Unlock()
	if s == nil {
		return
	}
	s.mu.Lock()
	s.started = time.Now()
	s.mu.Unlock()
}

// Stop finishes immediately as MP4 or discards the clip. GIF/WebP are opt-in
// from the export panel: transcoding a short clip by default made an 8 s stop
// wait for a full decode + quantize pass even though the MP4 was already
// written. The interactive 完成 button uses Finish instead.
func (m *Manager) Stop(cancel bool) {
	if cancel {
		m.mu.Lock()
		s := m.session
		m.session = nil
		m.mu.Unlock()
		if s == nil {
			return
		}
		s.destroy()
		if err := m.send(proto.Msg{T: proto.TRecordCancel}); err != nil {
			log.Printf("rec: %s: %v", proto.TRecordCancel, err)
		}
		return
	}
	m.mu.Lock()
	s := m.session
	m.mu.Unlock()
	if s == nil {
		return
	}
	m.export(s, "mp4", 1)
}

// Finish pauses the capture and opens the export panel. Pausing first keeps
// the time spent choosing a format out of the clip.
func (m *Manager) Finish() {
	m.mu.Lock()
	s := m.session
	m.mu.Unlock()
	if s == nil || s.stopping() {
		return
	}
	if !s.togglePauseIfRunning() {
		// Already paused: nothing to send.
	}
	s.openExport()
}

// export closes the UI and asks the engine to finalize with format/speed.
func (m *Manager) export(s *session, format string, speed float64) {
	if s == nil {
		return
	}
	if s.opt.Quick || format == "" {
		format = "mp4"
	}
	if speed <= 0 {
		speed = 1
	}
	m.mu.Lock()
	if m.session == s {
		m.session = nil
	}
	m.mu.Unlock()
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	s.mu.Unlock()
	m.mu.Lock()
	m.saving = s
	m.mu.Unlock()
	s.closeAux()
	s.savingSig.Set(true)
	// GIF/WebP transcodes can be slow, but the engine notifies as soon as the
	// file is on disk. This is only a fallback for a dead engine.
	time.AfterFunc(5*time.Minute, func() {
		mygo.RunOnMain(func() { m.finish(s) })
	})
	msg := proto.Msg{T: proto.TRecordStop, ExportFormat: format, ExportSpeed: speed}
	if err := m.send(msg); err != nil {
		log.Printf("rec: %s: %v", proto.TRecordStop, err)
		m.finish(s)
	}
}

// TogglePause pauses or resumes the running recording.
func (m *Manager) TogglePause() {
	m.mu.Lock()
	s := m.session
	m.mu.Unlock()
	if s == nil {
		return
	}
	paused := s.togglePause()
	s.stateSig.Set(paused)
	if err := m.send(proto.Msg{T: proto.TRecordPause}); err != nil {
		log.Printf("rec: pause: %v", err)
	}
}

// Failed handles the engine refusing or aborting a recording: the bar shows a
// short error and closes itself.
func (m *Manager) Failed(text string) {
	m.mu.Lock()
	s := m.session
	if s != nil {
		m.session = nil
	} else {
		s = m.saving
		m.saving = nil
	}
	m.mu.Unlock()
	if s == nil {
		return
	}
	s.closeAux()
	if s.savingSig.Peek() {
		log.Printf("rec: engine failed while saving: %s", text)
		s.savingSig.Set(false)
		s.clockSig.Set("保存失败")
		time.AfterFunc(3*time.Second, func() {
			mygo.RunOnMain(s.destroy)
		})
		return
	}
	log.Printf("rec: engine stopped: %s", text)
	s.failWith("录制失败")
}

// Saved closes the "保存中…" bar once the engine reports the final path, shows
// a system notification that names the file (clicking it opens the folder),
// and leaves a short "重新录制" affordance in its place.
func (m *Manager) Saved(path string) {
	m.mu.Lock()
	s := m.saving
	if s == nil {
		s = m.session
	}
	if m.saving == s {
		m.saving = nil
	}
	if m.session == s {
		m.session = nil
	}
	m.mu.Unlock()
	if s == nil {
		return
	}
	s.closeAux()
	s.mu.Lock()
	s.saved = true
	s.savedPath = path
	s.mu.Unlock()
	s.savingSig.Set(false)
	s.savedSig.Set(true)
	s.clockSig.Set("已保存")
	if m.notify != nil && path != "" {
		go m.notify(path)
	}
	time.AfterFunc(20*time.Second, func() {
		mygo.RunOnMain(s.destroy)
	})
}

// notifySaved uses the Windows notification area (a toast on Windows 10+)
// instead of the clipboard panel, which is usually hidden while recording.
func notifySaved(path string) {
	if path == "" {
		return
	}
	n := mygo.NewNotification(mygo.NotificationOptions{
		ID:    "rec-saved:" + path,
		Title: "录屏已保存",
		Body:  path + "\n点击打开所在文件夹",
	})
	n.OnClick(func() {
		if err := revealFile(path); err != nil {
			log.Printf("rec: open %s: %v", path, err)
		}
	})
	if err := n.Show(); err != nil {
		log.Printf("rec: notification: %v", err)
	}
}

// OpenAnnotations toggles the live annotation palette for the recording.
func (m *Manager) OpenAnnotations() {
	m.mu.Lock()
	s := m.session
	m.mu.Unlock()
	if s == nil || s.stopped {
		return
	}
	s.toggleAnnot()
}

// finish closes a bar that is past the recording stage.
func (m *Manager) finish(s *session) {
	m.detach(s)
	s.destroy()
}

func (m *Manager) detach(s *session) {
	m.mu.Lock()
	if m.session == s {
		m.session = nil
	}
	if m.saving == s {
		m.saving = nil
	}
	m.mu.Unlock()
}

type session struct {
	mgr      *Manager
	started  time.Time
	clockSig *ui.Signal[string]
	stateSig *ui.Signal[bool]
	stopCh   chan struct{}
	app      string
	title    string
	opt      StartOptions
	barX     int
	barY     int
	rect     image.Rectangle

	win       *mygo.Window
	annot     *annotSession
	exportWin *mygo.Window
	closeOnce sync.Once

	mu        sync.Mutex
	paused    bool
	pausedAt  time.Time
	pausedFor time.Duration
	stopped   bool
	saved     bool
	savedPath string
	savingSig *ui.Signal[bool]
	savedSig  *ui.Signal[bool]
	exporting bool
	barBG     bool
}

func (s *session) startClock() {
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-s.stopCh:
				return
			case <-ticker.C:
				mygo.RunOnMain(func() {
					s.mu.Lock()
					stopped, saved := s.stopped, s.saved
					s.mu.Unlock()
					if stopped || saved {
						return
					}
					s.clockSig.Set(formatClock(s.elapsed()))
				})
			}
		}
	}()
}

func (s *session) elapsed() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := time.Since(s.started) - s.pausedFor
	if s.paused {
		d -= time.Since(s.pausedAt)
	}
	return d
}

func (s *session) togglePause() bool {
	s.mu.Lock()
	if s.paused {
		s.pausedFor += time.Since(s.pausedAt)
		s.paused = false
	} else {
		s.paused = true
		s.pausedAt = time.Now()
	}
	paused := s.paused
	s.mu.Unlock()
	return paused
}

// togglePauseIfRunning pauses only when the engine is actually running.
func (s *session) togglePauseIfRunning() bool {
	s.mu.Lock()
	paused := s.paused
	s.mu.Unlock()
	if paused {
		return false
	}
	paused = s.togglePause()
	s.stateSig.Set(paused)
	if err := s.mgr.send(proto.Msg{T: proto.TRecordPause}); err != nil {
		log.Printf("rec: pause: %v", err)
	}
	return paused
}

func (s *session) stopping() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stopped
}

func (s *session) toggleAnnot() {
	if s.annot != nil {
		s.annot.close()
		s.annot = nil
		return
	}
	s.annot = newAnnotSession(s.mgr, s, s.rect)
	s.annot.show()
}

func (s *session) openExport() {
	if s.exportWin != nil {
		return
	}
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.exporting = true
	s.mu.Unlock()
	s.showExport()
}

// closeAux destroys the annotation and export windows before finalizing.
func (s *session) closeAux() {
	if s.annot != nil {
		s.annot.destroy()
		s.annot = nil
	}
	if s.exportWin != nil {
		s.exportWin.Destroy()
		s.exportWin = nil
	}
	s.mu.Lock()
	s.exporting = false
	s.mu.Unlock()
}

// restart re-records the same rectangle after a saved clip.
func (s *session) restart() {
	opt := s.opt
	s.destroy()
	s.mgr.StartWith(opt)
}

// openSavedFolder reveals the clip that was just written, so the bar and the
// system notification both answer "where did it go?" in one click.
func (s *session) openSavedFolder() {
	s.mu.Lock()
	path := s.savedPath
	s.mu.Unlock()
	if path == "" {
		return
	}
	if err := revealFile(path); err != nil {
		log.Printf("rec: open %s: %v", path, err)
		s.clockSig.Set("打开失败")
	}
}

// destroy closes the bar window and stops the clock. Safe to call twice (Stop
// and the failure timer can both reach it).
func (s *session) destroy() {
	s.closeOnce.Do(func() { close(s.stopCh) })
	s.closeAux()
	if s.win != nil {
		s.win.Destroy()
		s.win = nil
	}
}

func (s *session) failWith(text string) {
	s.clockSig.Set(text)
	time.AfterFunc(1800*time.Millisecond, func() {
		mygo.RunOnMain(s.destroy)
	})
}

func formatClock(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}
