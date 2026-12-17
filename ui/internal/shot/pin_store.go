//go:build !noscreencapture

package shot

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	sty "github.com/egoist/mygo/style"
	"github.com/winpaste/ui/internal/proto"
)

// pinGroup is one named pin group. Every group owns a border color, so pins
// from different groups stay distinguishable on screen.
type pinGroup struct {
	Name  string     `json:"name"`
	Color color.RGBA `json:"color"`
}

func defaultPinGroups() []pinGroup {
	return []pinGroup{
		{Name: "默认", Color: color.RGBA{0, 150, 255, 255}},
		{Name: "工作", Color: color.RGBA{46, 204, 113, 255}},
		{Name: "参考", Color: color.RGBA{245, 178, 66, 255}},
		{Name: "临时", Color: color.RGBA{186, 104, 200, 255}},
	}
}

type pinState struct {
	ID       int64   `json:"id"`
	File     string  `json:"file"`
	X        int     `json:"x"`
	Y        int     `json:"y"`
	W        int     `json:"w"`
	H        int     `json:"h"`
	Zoom     float64 `json:"zoom"`
	Opacity  float64 `json:"opacity"`
	Group    int     `json:"group"`
	Name     string  `json:"name,omitempty"`
	Top      bool    `json:"top"`
	Locked   bool    `json:"locked"`
	Thumb    bool    `json:"thumb,omitempty"`
	ThumbX   float64 `json:"thumb_x,omitempty"`
	ThumbY   float64 `json:"thumb_y,omitempty"`
	ThumbW   float64 `json:"thumb_w,omitempty"`
	ThumbH   float64 `json:"thumb_h,omitempty"`
	LiveHWND uint64  `json:"live_hwnd,omitempty"`
}

type pinIndex struct {
	Version int        `json:"version"`
	Groups  []pinGroup `json:"groups"`
	Pins    []pinState `json:"pins"`
}

type closedPin struct {
	img     *image.RGBA
	phys    image.Rectangle
	zoom    float64
	opacity float64
	group   int
	name    string
	top     bool
}

func (m *Manager) groupColor(i int) sty.Color {
	if len(m.groups) == 0 {
		return sty.RGBA(0, 150, 255, 0.95)
	}
	return groupColorOf(m.groups[max(0, min(i, len(m.groups)-1))].Color)
}

func (m *Manager) pinsDir() string {
	dir := m.opts.DataDir
	if dir == "" {
		dir = defaultShotDir()
	}
	return filepath.Join(dir, "pins")
}

func (m *Manager) pinIndexPath() string { return filepath.Join(m.pinsDir(), "index.json") }

// saveSoon debounces index writes: dragging a pin and scrolling opacity must
// not hit the disk on every frame.
func (m *Manager) saveSoon() {
	if !m.pinsLoaded || m.opts.DataDir == "" {
		return
	}
	m.pinsDirty = true
	if m.pinTimer != nil {
		return
	}
	m.pinTimer = time.AfterFunc(400*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			m.pinTimer = nil
			m.flushPins()
		})
	})
}

func (m *Manager) flushPins() {
	if !m.pinsDirty || !m.pinsLoaded {
		return
	}
	m.pinsDirty = false
	dir := m.pinsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("shot: pins dir: %v", err)
		return
	}
	idx := pinIndex{Version: 1, Groups: m.groups}
	keep := map[string]bool{}
	for p := range m.pins {
		if p.img == nil {
			continue
		}
		st := p.state()
		st.File = "pin-" + strconv.FormatInt(p.id, 10) + ".png"
		path := filepath.Join(dir, st.File)
		keep[st.File] = true
		if err := writePNGFile(path, p.img); err != nil {
			log.Printf("shot: pin png: %v", err)
			continue
		}
		idx.Pins = append(idx.Pins, st)
	}
	sort.Slice(idx.Pins, func(i, j int) bool { return idx.Pins[i].ID < idx.Pins[j].ID })
	raw, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return
	}
	tmp := m.pinIndexPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		log.Printf("shot: pin index: %v", err)
		return
	}
	_ = os.Rename(tmp, m.pinIndexPath())
	m.cleanPinFiles(dir, keep)
}

func (m *Manager) cleanPinFiles(dir string, keep map[string]bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "pin-") || !strings.HasSuffix(name, ".png") || keep[name] {
			continue
		}
		_ = os.Remove(filepath.Join(dir, name))
	}
}

func writePNGFile(path string, img *image.RGBA) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	err = enc.Encode(f, img)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func (m *Manager) loadPins() {
	m.pinsLoaded = true
	raw, err := os.ReadFile(m.pinIndexPath())
	if err != nil {
		return
	}
	var idx pinIndex
	if json.Unmarshal(raw, &idx) != nil {
		return
	}
	if len(idx.Groups) > 0 {
		m.groups = idx.Groups
	}
	dir := m.pinsDir()
	for _, st := range idx.Pins {
		if st.File == "" || st.W <= 0 || st.H <= 0 {
			continue
		}
		f, err := os.Open(filepath.Join(dir, st.File))
		if err != nil {
			continue
		}
		img, err := png.Decode(f)
		_ = f.Close()
		if err != nil {
			continue
		}
		rgba, ok := img.(*image.RGBA)
		if !ok {
			b := img.Bounds()
			rgba = image.NewRGBA(b)
			for y := b.Min.Y; y < b.Max.Y; y++ {
				for x := b.Min.X; x < b.Max.X; x++ {
					rgba.Set(x, y, img.At(x, y))
				}
			}
		}
		p := newPin(m, rgba, image.Rect(st.X, st.Y, st.X+st.W, st.Y+st.H))
		p.id = st.ID
		if st.ID >= m.nextPinID {
			m.nextPinID = st.ID + 1
		}
		p.zoom = clampFloat(st.Zoom, 0.1, 8)
		p.opacity = clampFloat(st.Opacity, 0.15, 1)
		p.group = max(0, min(st.Group, len(m.groups)-1))
		p.name = st.Name
		p.top = st.Top
		p.locked = st.Locked
		p.thumb = st.Thumb
		if st.ThumbW > 0 {
			p.thumbSrc = rectF{X: st.ThumbX, Y: st.ThumbY, W: st.ThumbW, H: st.ThumbH}
		}
		p.liveHwnd = uintptr(st.LiveHWND)
		m.pins[p] = struct{}{}
		p.show()
	}
	log.Printf("shot: restored %d pins", len(idx.Pins))
}

func (m *Manager) closedPin(p *pinWindow) {
	if p.img == nil {
		return
	}
	m.lastClosed = &closedPin{
		img:     cloneRGBA(p.img),
		phys:    p.phys,
		zoom:    p.zoom,
		opacity: p.opacity,
		group:   p.group,
		name:    p.name,
		top:     p.top,
	}
	m.saveSoon()
}

// RestoreLastClosed restores the pin closed last (Ctrl+3).
func (m *Manager) RestoreLastClosed() {
	c := m.lastClosed
	if c == nil || c.img == nil {
		m.toast("没有最近关闭的贴图")
		return
	}
	m.lastClosed = nil
	p := newPin(m, cloneRGBA(c.img), c.phys)
	p.zoom = c.zoom
	p.opacity = c.opacity
	p.group = c.group
	p.name = c.name
	p.top = c.top
	m.pins[p] = struct{}{}
	p.show()
	m.saveSoon()
}

// PinClipboard pins an image, text, color or image file from the clipboard
// (Ctrl+2). Reading happens off the UI thread; the window is created on it.
func (m *Manager) PinClipboard() {
	go func() {
		img, name, err := readClipboardForPin()
		if err != nil || img == nil {
			mygo.RunOnMain(func() { m.toast("剪贴板里没有可贴图的内容") })
			return
		}
		mygo.RunOnMain(func() {
			b := img.Bounds()
			phys := image.Rect(160, 160, 160+b.Dx(), 160+b.Dy())
			p := newPin(m, img, phys)
			p.name = name
			m.pins[p] = struct{}{}
			p.show()
			m.saveSoon()
		})
	}()
}

// PinWindow pins a live window capture (Alt+W): the image refreshes from the
// HWND and the pin follows the window's DWM frame.
func (m *Manager) PinWindow(hwnd uintptr, app, title string) {
	if hwnd == 0 {
		return
	}
	img := captureWindowImage(hwnd)
	if img == nil {
		m.toast("窗口截取失败")
		return
	}
	r := windowPhysical(hwnd)
	if r.Empty() {
		r = image.Rect(120, 120, 120+img.Rect.Dx(), 120+img.Rect.Dy())
	}
	p := newPin(m, img, r)
	p.liveHwnd = hwnd
	p.name = pinLabel(app, title)
	m.pins[p] = struct{}{}
	p.show()
	m.saveSoon()
}

func (m *Manager) keepOnlyPin(p *pinWindow) {
	hidden := 0
	for q := range m.pins {
		if q != p && q.hidden {
			hidden++
		}
	}
	if hidden > 0 {
		for q := range m.pins {
			if q != p && q.hidden {
				q.hidden = false
				if q.win != nil {
					q.win.ShowInactive()
				}
			}
		}
		return
	}
	for q := range m.pins {
		if q == p {
			continue
		}
		q.hidden = true
		if q.win != nil {
			q.win.Hide()
		}
	}
}

func (m *Manager) hideAllPins() {
	for p := range m.pins {
		p.hidden = true
		if p.win != nil {
			p.win.Hide()
		}
	}
}

func (m *Manager) showAllPins() {
	for p := range m.pins {
		p.hidden = false
		if p.win != nil {
			p.win.ShowInactive()
		}
	}
}

func (m *Manager) closeAllPins() {
	list := make([]*pinWindow, 0, len(m.pins))
	for p := range m.pins {
		list = append(list, p)
	}
	for _, p := range list {
		if !p.locked {
			p.close()
		}
	}
}

// HideAllPins hides every pin (Ctrl+Shift+2).
func (m *Manager) HideAllPins() { m.hideAllPins() }

// CloseAllPins closes every unlocked pin (Alt+2).
func (m *Manager) CloseAllPins() { m.closeAllPins() }

func (m *Manager) ToggleClickThroughAll() {
	on := false
	for p := range m.pins {
		if !p.clickThrough {
			on = true
		}
	}
	for p := range m.pins {
		p.clickThrough = on
		p.syncWindow()
	}
	if on {
		m.toast("贴图鼠标穿透已开启")
	} else {
		m.toast("贴图鼠标穿透已关闭")
	}
}

func (m *Manager) cyclePin(p *pinWindow, back bool) {
	list := make([]*pinWindow, 0, len(m.pins))
	for q := range m.pins {
		if !q.hidden {
			list = append(list, q)
		}
	}
	if len(list) < 2 {
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].id < list[j].id })
	at := 0
	for i, q := range list {
		if q == p {
			at = i
		}
	}
	step := 1
	if back {
		step = -1
	}
	next := list[(at+step+len(list))%len(list)]
	if next.win != nil {
		next.win.ShowInactive()
		next.win.Focus()
	}
}

func (m *Manager) bringNextPin() {
	var first *pinWindow
	for p := range m.pins {
		if p.hidden {
			continue
		}
		if first == nil || p.id < first.id {
			first = p
		}
	}
	if first != nil && first.win != nil {
		first.win.ShowInactive()
		first.win.Focus()
	}
}

func (m *Manager) renamePin(p *pinWindow) {
	p.renameOn.Set(true)
	p.renameVal.Set(p.name)
}

func (m *Manager) setPinGroup(i int) {
	if len(m.groups) == 0 {
		return
	}
	m.activeGroup = max(0, min(i, len(m.groups)-1))
	m.refreshMenu()
	m.toast("当前贴图组：" + m.groups[m.activeGroup].Name)
}

func (m *Manager) NewPinGroup() {
	n := len(m.groups) + 1
	palette := []color.RGBA{
		{0, 150, 255, 255}, {46, 204, 113, 255}, {245, 178, 66, 255},
		{186, 104, 200, 255}, {0, 188, 212, 255}, {255, 112, 67, 255},
	}
	m.groups = append(m.groups, pinGroup{
		Name:  fmt.Sprintf("分组 %d", n),
		Color: palette[(n-1)%len(palette)],
	})
	m.activeGroup = len(m.groups) - 1
	m.saveSoon()
	m.refreshMenu()
	m.toast("已新建：" + m.groups[m.activeGroup].Name)
}

func (m *Manager) DeleteActiveGroup() {
	if len(m.groups) <= 1 {
		m.toast("至少保留一个贴图组")
		return
	}
	gone := m.activeGroup
	for p := range m.pins {
		if p.group == gone {
			p.group = 0
			p.syncWindow()
		}
	}
	m.groups = append(m.groups[:gone], m.groups[gone+1:]...)
	for p := range m.pins {
		if p.group > gone {
			p.group--
		}
	}
	m.activeGroup = max(0, gone-1)
	m.saveSoon()
	m.refreshMenu()
}

// PinMenu is spliced into the host tray menu. Every action runs on mygo's
// main thread, as the tray callback may arrive on the message thread only.
func (m *Manager) PinMenu() []*mygo.MenuItem {
	items := []*mygo.MenuItem{
		{Label: "恢复最近关闭的贴图", Click: func(*mygo.MenuItem, *mygo.Window) {
			mygo.RunOnMain(m.RestoreLastClosed)
		}},
		{Label: "粘贴剪贴板为贴图", Click: func(*mygo.MenuItem, *mygo.Window) {
			m.PinClipboard()
		}},
		mygo.Separator(),
	}
	for i, g := range m.groups {
		i := i
		label := "贴图组：" + g.Name
		if i == m.activeGroup {
			label = "● " + label
		}
		items = append(items, &mygo.MenuItem{Label: label, Click: func(*mygo.MenuItem, *mygo.Window) {
			mygo.RunOnMain(func() { m.setPinGroup(i) })
		}})
	}
	items = append(items,
		&mygo.MenuItem{Label: "新建贴图组", Click: func(*mygo.MenuItem, *mygo.Window) {
			mygo.RunOnMain(m.NewPinGroup)
		}},
		&mygo.MenuItem{Label: "删除当前贴图组", Click: func(*mygo.MenuItem, *mygo.Window) {
			mygo.RunOnMain(m.DeleteActiveGroup)
		}},
		mygo.Separator(),
		&mygo.MenuItem{Label: "显示全部贴图", Click: func(*mygo.MenuItem, *mygo.Window) {
			mygo.RunOnMain(m.showAllPins)
		}},
		&mygo.MenuItem{Label: "鼠标穿透（切换）", Click: func(*mygo.MenuItem, *mygo.Window) {
			mygo.RunOnMain(m.ToggleClickThroughAll)
		}},
		&mygo.MenuItem{Label: "关闭全部贴图", Click: func(*mygo.MenuItem, *mygo.Window) {
			mygo.RunOnMain(m.closeAllPins)
		}},
	)
	return items
}

func (m *Manager) toast(text string) {
	if m.send != nil {
		_ = m.send(protoToast(text))
	}
}

func protoToast(text string) proto.Msg { return proto.Msg{T: "toast", Text: text} }

// readClipboardForPin reads the best pin payload from the clipboard. It is
// called on a worker goroutine, so it opens the clipboard with retries.
func readClipboardForPin() (*image.RGBA, string, error) {
	img, err := readClipboardImage()
	if err == nil && img != nil {
		return img, "剪贴板图片", nil
	}
	if text, err := readClipboardText(); err == nil && strings.TrimSpace(text) != "" {
		if c, ok := parseColorString(text); ok {
			return colorSwatch(c, strings.TrimSpace(text)), "颜色 " + strings.TrimSpace(text), nil
		}
		return renderTextImage(text), "剪贴板文字", nil
	}
	if path, err := readClipboardImageFile(); err == nil && path != "" {
		f, err := os.Open(path)
		if err != nil {
			return nil, "", err
		}
		defer f.Close()
		src, _, err := image.Decode(f)
		if err != nil {
			return nil, "", err
		}
		return toRGBA(src), filepath.Base(path), nil
	}
	return nil, "", fmt.Errorf("empty clipboard")
}

var clipboardMu sync.Mutex

func colorSwatch(c color.RGBA, label string) *image.RGBA {
	w, h := 320, 180
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	ink := color.RGBA{255, 255, 255, 255}
	if int(c.R)*299+int(c.G)*587+int(c.B)*114 > 140000 {
		ink = color.RGBA{24, 26, 30, 255}
	}
	drawExportTexts(img, []exportText{{text: label, x: 16, y: float64(h) - 44,
		size: 20, ink: ink}})
	return img
}

func renderTextImage(text string) *image.RGBA {
	r := []rune(strings.ReplaceAll(text, "\r\n", "\n"))
	lines := wrapRunes(r, 46)
	lineH := 26
	w := 640
	h := max(80, len(lines)*lineH+32)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{252, 252, 250, 255})
		}
	}
	var texts []exportText
	for i, line := range lines {
		texts = append(texts, exportText{
			text: line, x: 16, y: float64(16 + i*lineH), size: 18,
			ink: color.RGBA{32, 34, 40, 255},
		})
	}
	drawExportTexts(img, texts)
	return img
}

func wrapRunes(r []rune, width int) []string {
	var out []string
	for _, part := range strings.Split(string(r), "\n") {
		runes := []rune(part)
		for len(runes) > width {
			out = append(out, string(runes[:width]))
			runes = runes[width:]
		}
		out = append(out, string(runes))
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}

func toRGBA(src image.Image) *image.RGBA {
	if r, ok := src.(*image.RGBA); ok {
		return cloneRGBA(r)
	}
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			out.Set(x-b.Min.X, y-b.Min.Y, src.At(x, y))
		}
	}
	return out
}

func parseColorString(s string) (color.RGBA, bool) {
	s = strings.TrimSpace(strings.ToLower(s))
	if strings.HasPrefix(s, "#") && (len(s) == 4 || len(s) == 7) {
		if len(s) == 4 {
			s = string([]byte{'#', s[1], s[1], s[2], s[2], s[3], s[3]})
		}
		v, err := strconv.ParseUint(s[1:], 16, 32)
		if err != nil {
			return color.RGBA{}, false
		}
		return color.RGBA{uint8(v >> 16), uint8(v >> 8), uint8(v), 255}, true
	}
	if strings.HasPrefix(s, "rgb(") && strings.HasSuffix(s, ")") {
		parts := strings.Split(s[4:len(s)-1], ",")
		if len(parts) == 3 {
			var c [3]uint8
			for i := range parts {
				v, err := strconv.Atoi(strings.TrimSpace(parts[i]))
				if err != nil || v < 0 || v > 255 {
					return color.RGBA{}, false
				}
				c[i] = uint8(v)
			}
			return color.RGBA{c[0], c[1], c[2], 255}, true
		}
	}
	return color.RGBA{}, false
}
