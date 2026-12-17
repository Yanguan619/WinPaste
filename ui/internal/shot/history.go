//go:build !noscreencapture

package shot

import (
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// historyShot is one captured screenshot, already baked with annotations.
type historyShot struct {
	Path  string `json:"path"`
	X0    int    `json:"x0"`
	Y0    int    `json:"y0"`
	X1    int    `json:"x1"`
	Y1    int    `json:"y1"`
	Time  int64  `json:"time"`
	App   string `json:"app,omitempty"`
	Title string `json:"title,omitempty"`
}

func (h historyShot) rect() image.Rectangle {
	return image.Rect(h.X0, h.Y0, h.X1, h.Y1)
}

// selectionRecord remembers a selection so R / Shift+R can bring it back.
type selectionRecord struct {
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
	W     float64 `json:"w"`
	H     float64 `json:"h"`
	MX0   int     `json:"mx0"`
	MY0   int     `json:"my0"`
	MX1   int     `json:"mx1"`
	MY1   int     `json:"my1"`
	Time  int64   `json:"time"`
	App   string  `json:"app,omitempty"`
	Title string  `json:"title,omitempty"`
}

type historyIndex struct {
	Shots      []historyShot     `json:"shots"`
	Selections []selectionRecord `json:"selections"`
}

// history keeps the last N screenshots on disk and the last N selections in a
// small JSON index. Both caps are user settings; zero disables that list.
type history struct {
	mu        sync.Mutex
	dir       string
	shotLimit int
	selLimit  int
	shotList  []historyShot
	selection []selectionRecord
}

func newHistory(dir string, shotLimit, selLimit int) *history {
	h := &history{}
	h.configure(dir, shotLimit, selLimit)
	return h
}

func (h *history) configure(dir string, shotLimit, selLimit int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if dir == "" {
		dir = defaultShotDir()
	}
	dir = filepath.Join(dir, "shots")
	if h.dir != dir {
		h.dir = dir
		h.shotList = nil
		h.selection = nil
		h.load()
	}
	h.shotLimit = max(0, min(shotLimit, 1000))
	h.selLimit = max(0, min(selLimit, 1000))
	h.trimLocked()
}

func defaultShotDir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "com.winpaste.app")
}

func (h *history) indexPath() string { return filepath.Join(h.dir, "index.json") }

func (h *history) load() {
	raw, err := os.ReadFile(h.indexPath())
	if err != nil {
		return
	}
	var idx historyIndex
	if json.Unmarshal(raw, &idx) != nil {
		return
	}
	h.shotList = idx.Shots
	h.selection = idx.Selections
	filtered := h.shotList[:0]
	for _, s := range h.shotList {
		if _, err := os.Stat(s.Path); err == nil {
			filtered = append(filtered, s)
		}
	}
	h.shotList = filtered
}

func (h *history) saveIndexLocked() {
	if h.dir == "" {
		return
	}
	if err := os.MkdirAll(h.dir, 0o755); err != nil {
		return
	}
	idx := historyIndex{Shots: h.shotList, Selections: h.selection}
	raw, err := json.Marshal(idx)
	if err != nil {
		return
	}
	tmp := h.indexPath() + ".tmp"
	if os.WriteFile(tmp, raw, 0o644) == nil {
		_ = os.Rename(tmp, h.indexPath())
	}
}

// addShot writes img as a PNG and remembers it. The returned path is empty
// when the cap is zero or the write failed.
func (h *history) addShot(img *image.RGBA, phys image.Rectangle, app, title string) string {
	if underTest() {
		return ""
	}
	if img == nil {
		return ""
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.shotLimit == 0 || h.dir == "" {
		return ""
	}
	if err := os.MkdirAll(h.dir, 0o755); err != nil {
		return ""
	}
	name := "shot-" + strconv.FormatInt(time.Now().UnixNano(), 10) + ".png"
	path := filepath.Join(h.dir, name)
	f, err := os.Create(path)
	if err != nil {
		return ""
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	err = enc.Encode(f, img)
	_ = f.Close()
	if err != nil {
		_ = os.Remove(path)
		return ""
	}
	h.shotList = append(h.shotList, historyShot{
		Path: path,
		X0:   phys.Min.X, Y0: phys.Min.Y, X1: phys.Max.X, Y1: phys.Max.Y,
		Time: time.Now().UnixMilli(),
		App:  app, Title: title,
	})
	h.trimLocked()
	h.saveIndexLocked()
	return path
}

// addSelection remembers a DIP selection bound to the monitor it was made on.
func (h *history) addSelection(sel rectF, monitor image.Rectangle, app, title string) {
	if underTest() {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.selLimit == 0 || sel.empty() {
		return
	}
	h.selection = append(h.selection, selectionRecord{
		X: sel.X, Y: sel.Y, W: sel.W, H: sel.H,
		MX0: monitor.Min.X, MY0: monitor.Min.Y,
		MX1: monitor.Max.X, MY1: monitor.Max.Y,
		Time: time.Now().UnixMilli(),
		App:  app, Title: title,
	})
	h.trimLocked()
	h.saveIndexLocked()
}

// underTest keeps unit tests from writing history into the user's real app
// data directory.
func underTest() bool {
	return strings.Contains(os.Args[0], ".test")
}

func (h *history) trim() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.trimLocked()
}

func (h *history) trimLocked() {
	if len(h.shotList) > h.shotLimit {
		drop := h.shotList[:len(h.shotList)-h.shotLimit]
		for _, s := range drop {
			if strings.HasPrefix(filepath.Base(s.Path), "shot-") {
				_ = os.Remove(s.Path)
			}
		}
		h.shotList = append([]historyShot(nil), h.shotList[len(h.shotList)-h.shotLimit:]...)
	}
	if len(h.selection) > h.selLimit {
		h.selection = append([]selectionRecord(nil), h.selection[len(h.selection)-h.selLimit:]...)
	}
}

func (h *history) shots() []historyShot {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]historyShot(nil), h.shotList...)
}

func (h *history) selections() []selectionRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]selectionRecord(nil), h.selection...)
}

// latestShot returns the newest history entry, or the zero value.
func (h *history) latestShot() historyShot {
	list := h.shots()
	if len(list) == 0 {
		return historyShot{}
	}
	return list[len(list)-1]
}

// loadShot decodes one history PNG for the overlay's preview mode.
func (h *history) loadShot(s historyShot) (*image.RGBA, error) {
	f, err := os.Open(s.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return nil, err
	}
	if rgba, ok := img.(*image.RGBA); ok {
		return rgba, nil
	}
	b := img.Bounds()
	rgba := image.NewRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			rgba.Set(x, y, img.At(x, y))
		}
	}
	return rgba, nil
}

// selectionsFor returns the selection history of one monitor, oldest first.
func (h *history) selectionsFor(monitor image.Rectangle) []selectionRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	var matched []selectionRecord
	for _, r := range h.selection {
		if r.MX0 == monitor.Min.X && r.MY0 == monitor.Min.Y &&
			r.MX1 == monitor.Max.X && r.MY1 == monitor.Max.Y {
			matched = append(matched, r)
		}
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].Time < matched[j].Time })
	return matched
}
