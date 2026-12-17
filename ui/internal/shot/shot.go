//go:build !noscreencapture

// Package shot is the screenshot surface: it captures the monitor under the
// cursor, lets the user drag a region over a dimmed live image, then copies the
// crop to the clipboard or pins it on the desktop.
//
// It owns no clipboard history: writing CF_DIB is enough for the Rust engine's
// clipboard monitor to store the image through its normal pipeline.
package shot

import (
	"image"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/winpaste/ui/internal/proto"
	"github.com/winpaste/ui/internal/rec"
)

// Manager keeps the overlay and the pinned images alive. All methods run on
// mygo's main thread.
type Manager struct {
	send    func(proto.Msg) error
	overlay *overlay
	pins    map[*pinWindow]struct{}
	rec     *rec.Manager
	opts    Options
	hist    *history
	seq     atomic.Int32
	pending map[int32]ocrRequest

	// Pins: groups, persistence and the last closed pin (Ctrl+3).
	groups      []pinGroup
	activeGroup int
	nextPinID   int64
	pinsLoaded  bool
	pinsDirty   bool
	pinTimer    *time.Timer
	lastClosed  *closedPin
	menuRefresh func()
}

func New(send func(proto.Msg) error) *Manager {
	opts := defaultOptions()
	return &Manager{
		send:    send,
		pins:    map[*pinWindow]struct{}{},
		opts:    opts,
		hist:    newHistory(opts.DataDir, opts.History, opts.Selections),
		pending: map[int32]ocrRequest{},
		groups:  defaultPinGroups(),
	}
}

// Configure applies the settings snapshot pushed by the engine. It is called
// on the UI main thread, like every other Manager method.
func (m *Manager) Configure(settings map[string]string) {
	next := parseOptions(settings)
	dirChanged := next.DataDir != m.opts.DataDir
	limitsChanged := next.History != m.opts.History || next.Selections != m.opts.Selections
	m.opts = next
	if dirChanged || limitsChanged {
		m.hist.configure(next.DataDir, next.History, next.Selections)
	}
	if !m.pinsLoaded && next.DataDir != "" {
		m.loadPins()
	}
}

// Options returns a copy of the current screenshot settings.
func (m *Manager) Options() Options { return m.opts }

// SetMenuRefresh lets the host rebuild its tray menu when pin groups change.
func (m *Manager) SetMenuRefresh(fn func()) { m.menuRefresh = fn }

func (m *Manager) refreshMenu() {
	if m.menuRefresh != nil {
		m.menuRefresh()
	}
}

type ocrPurpose string

const (
	purposeOCR    ocrPurpose = "ocr"
	purposeMosaic ocrPurpose = "mosaic"
	purposeQR     ocrPurpose = "qr"
)

type ocrRequest struct {
	overlay *overlay
	purpose ocrPurpose
}

// requestOCR writes img to a temp PNG and asks the engine to recognize it.
// The engine deletes the file after reading it.
func (m *Manager) requestOCR(img *image.RGBA, purpose ocrPurpose, lang string) {
	if img == nil {
		return
	}
	seq := m.seq.Add(1)
	req := ocrRequest{overlay: m.overlay, purpose: purpose}
	m.pending[seq] = req
	path := filepath.Join(os.TempDir(), "winpaste-ocr-"+itoa(int(seq))+"-"+itoa(os.Getpid())+".png")
	go func() {
		f, err := os.Create(path)
		if err != nil {
			m.deliver(proto.Msg{T: proto.TOcrResult, Seq: int(seq), Error: "无法写入临时图片"})
			return
		}
		err = encodePNG(f, img)
		_ = f.Close()
		if err != nil {
			_ = os.Remove(path)
			m.deliver(proto.Msg{T: proto.TOcrResult, Seq: int(seq), Error: "无法编码临时图片"})
			return
		}
		t := proto.TOcr
		if purpose == purposeQR {
			t = proto.TQr
		}
		msg := proto.Msg{T: t, Path: path, Lang: lang, Seq: int(seq)}
		if err := m.send(msg); err != nil {
			_ = os.Remove(path)
			m.deliver(proto.Msg{T: proto.TOcrResult, Seq: int(seq), Error: "引擎未连接"})
		}
	}()
}

// deliver hands an engine response back to the main thread, since overlay
// state is owned there.
func (m *Manager) deliver(msg proto.Msg) {
	mygo.RunOnMain(func() { m.handleResult(msg) })
}

// HandleOcrResult applies one OCR response. main.go calls it on the main
// thread.
func (m *Manager) HandleOcrResult(msg proto.Msg) { m.handleResult(msg) }

// HandleQrResult applies one QR response.
func (m *Manager) HandleQrResult(msg proto.Msg) { m.handleResult(msg) }

// HandleUiaScroll applies the long-screenshot scroll-container hint.
func (m *Manager) HandleUiaScroll(msg proto.Msg) {
	if m.overlay != nil {
		m.overlay.applyScrollHint(msg.Text)
	}
}

// HandleUiaElement applies the engine's element hit-test for the screenshot
// overlay. Elements are merged into the snap targets so hover, Tab and click
// all agree on where a control is.
func (m *Manager) HandleUiaElement(msg proto.Msg) {
	if m.overlay != nil {
		m.overlay.applyUiaElement(msg)
	}
}

func (m *Manager) handleResult(msg proto.Msg) {
	seq := int32(msg.Seq)
	req, ok := m.pending[seq]
	if !ok {
		return
	}
	delete(m.pending, seq)
	if req.overlay == nil || req.overlay.closed {
		return
	}
	switch msg.T {
	case proto.TQrResult:
		req.overlay.applyQRResult(msg)
	default:
		req.overlay.applyOCRResult(msg, req.purpose)
	}
}

func encodePNG(f *os.File, img *image.RGBA) error {
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	return enc.Encode(f, img)
}

// SetRecorder wires the screen recorder into the overlay's record button.
func (m *Manager) SetRecorder(r *rec.Manager) {
	m.rec = r
}

// Capture grabs the monitor under the cursor and opens the selection overlay.
func (m *Manager) Capture() {
	m.capture(false, "")
}

// Record opens the same overlay, with Enter starting a recording.
func (m *Manager) Record() {
	m.capture(true, "")
}

// RecordQuick records the whole monitor under the cursor immediately, always
// as MP4. It powers the tray's "快速录制" entry and skips the overlay so the
// user does not have to drag a selection for a short clip.
func (m *Manager) RecordQuick() {
	if m.rec == nil {
		return
	}
	if m.rec.Recording() {
		m.rec.Stop(false)
		return
	}
	sc, err := captureMonitor()
	if err != nil || sc.phys.Empty() {
		log.Printf("shot: quick record capture: %v", err)
		_ = m.send(proto.Msg{T: "toast", Text: "快速录制启动失败"})
		return
	}
	m.rec.StartWith(rec.StartOptions{
		Rect:  sc.phys,
		BarX:  sc.phys.Min.X + 16,
		BarY:  sc.phys.Min.Y + 16,
		Quick: true,
	})
}

// CaptureMode opens the overlay with a quick action armed ("ocr" for the
// direct-OCR hotkey). Empty means "use the configured preset".
func (m *Manager) CaptureMode(mode string) {
	m.capture(false, mode)
}

// CaptureAll opens one overlay over the whole virtual desktop.
func (m *Manager) CaptureAll() {
	if m.overlay != nil {
		m.overlay.finish()
	}
	sc, err := captureVirtualScreen()
	if err != nil {
		log.Printf("shot: capture all: %v", err)
		_ = m.send(proto.Msg{T: "toast", Text: "多屏截图失败"})
		return
	}
	m.showOverlay(sc, false, "")
}

func (m *Manager) capture(recordMode bool, mode string) {
	if m.overlay != nil {
		m.overlay.finish()
	}
	sc, err := captureMonitor()
	if err != nil {
		log.Printf("shot: capture: %v", err)
		_ = m.send(proto.Msg{T: "toast", Text: "截图失败"})
		return
	}
	m.showOverlay(sc, recordMode, mode)
}

func (m *Manager) done() {
	m.overlay = nil
	_ = m.send(proto.Msg{T: "shot_done"})
	m.releaseCaptureMemory()
}

func (m *Manager) addPin(img *image.RGBA, phys image.Rectangle) {
	p := newPin(m, img, phys)
	m.pins[p] = struct{}{}
	p.show()
	m.saveSoon()
}

// PinImage pins img at phys. It exists for the off-engine demo and tests.
func (m *Manager) PinImage(img *image.RGBA, phys image.Rectangle) {
	m.addPin(img, phys)
}

func (m *Manager) removePin(p *pinWindow) {
	delete(m.pins, p)
	m.saveSoon()
	m.releaseCaptureMemory()
}

// releaseCaptureMemory returns the pages of the last capture once nothing
// holds its buffers. mygo runs Manager methods on the main thread, so the
// check is safe; the collection itself runs later, on its own goroutine.
func (m *Manager) releaseCaptureMemory() {
	if m.overlay != nil || len(m.pins) > 0 {
		return
	}
	if m.rec != nil && m.rec.Recording() {
		return
	}
	releaseCaptureMemorySoon()
}
