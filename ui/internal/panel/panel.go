// Package panel draws the clipboard panel. It owns no data source — the engine
// pushes entries over IPC and executes the actions.
//
// The layout ports the original frontend: AppHeader.tsx (search box, window
// pin, tag manager, settings, category chips) and ClipboardItem.tsx (card
// header, per-type preview, tag chips, hover action buttons), with the
// measurements taken from src/styles/components/clipboard-item.css.
package panel

import (
	"encoding/base64"
	"fmt"
	"image/png"
	"log"
	"os"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	fluent "github.com/Yanguan619/ui-common/mygo/ui-common"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
	"github.com/winpaste/ui/internal/winframe"
)

const (
	width  = 352
	height = 380
	// Windows' UI face: its hinting keeps 11–14px Chinese clear without the
	// thin-stroke jaggedness Noto's unhinted outlines show at 1x scaling.
	fontStack = "Microsoft YaHei UI"
)

// category is one chip of the filter row, as AppHeader.tsx lists them.
type category struct {
	key   string
	label string
	icon  *ui.SVG
	kinds []string
}

var categories = []category{
	{"clipboard", "clipboard", clipIcon, nil},
	{"apps", "应用", gridIcon, []string{"app"}},
	{"files", "文件搜索", filesIcon, []string{"file", "folder"}},
	{"text", "文本", nil, []string{"text"}},
	{"image", "图片", nil, []string{"image", "gif"}},
	{"file", "文件", nil, []string{"file"}},
	{"url", "URL", nil, []string{"url"}},
	{"code", "代码", nil, []string{"code"}},
	{"video", "视频", nil, []string{"video"}},
	{"rich_text", "富文本", nil, []string{"rich_text"}},
}

type storageState struct{ total, limit, deletable int }

// Panel is the UI state. Fields are read and written on the main thread only;
// IPC goroutines go through mygo.RunOnMain.
type Panel struct {
	win  *mygo.Window
	send func(proto.Msg) error

	all           []proto.Item
	shown         []proto.Item
	total         int
	query         string
	cat           string
	chosen        int
	queue         []int64
	visible       bool
	dark          bool
	compact       bool
	loadingMore   bool
	confirm       *Setting
	confirmDo     func()
	appSearch     bool
	clipboard     bool
	screenCapture bool
	admin         bool
	devMode       bool
	kbMode        bool
	mode          string
	settings      map[string]string
	openGroups    map[string]bool
	settingsPane  string
	tagsInfo      map[string]int
	tagColors     map[string]string
	renamingTag   string
	tagSel        string
	tagSort       string
	tagGrid       bool
	tagItems      []proto.Item
	storage       storageState
	storageOff    bool
	thumbs        map[any]*ui.Bitmap
	richCache     map[int64][]ui.Span
	hotkeySigs    map[string]*ui.Signal[ui.KeyShortcut]
	backdrop      *ui.Bitmap

	searchDebounce *time.Timer
	searchSeq      int

	// Signals backing the mounted view. The view runs once; these drive what
	// changes under it.
	listSig         *ui.Signal[[]proto.Item]
	querySig        *ui.Signal[string]
	catSig          *ui.Signal[string]
	modeSig         *ui.Signal[string]
	chosenSig       *ui.Signal[int]
	kbSig           *ui.Signal[bool]
	pinSig          *ui.Signal[bool]
	pinnedExpandSig *ui.Signal[bool]
	queueSig        *ui.Signal[[]int64]
	toastSig        *ui.Signal[string]
	editSig         *ui.Signal[int64]
	revealSig       *ui.Signal[map[int64]bool]
	searchOpenSig   *ui.Signal[bool]
	tagsSig         *ui.Signal[map[string]int]
	tagColorsSig    *ui.Signal[map[string]string]
	tagItemsSig     *ui.Signal[[]proto.Item]
	tagQuerySig     *ui.Signal[string]
	renameSig       *ui.Signal[string]
	confirmSig      *ui.Signal[bool]
	storageSig      *ui.Signal[storageState]
	cleanupSig      *ui.Signal[bool]
	cleanupList     *ui.Signal[[]proto.Item]
	settingsVer     *ui.Signal[int]
	tagsVer         *ui.Signal[int]
	showGen         *ui.Signal[int]
	widthSig        *ui.Signal[int]
	resizeGen       atomic.Uint64
	lifeGen         atomic.Uint64
	repairingFrame  bool

	listEl      *ui.ListElement[proto.Item, string]
	searchFocus *ui.Signal[int]
	tagFocus    *ui.Signal[int]

	// 设置弹窗：默认打开程序 / 更新 / 标签条目编辑
	appModalSig    *ui.Signal[string]
	appQuerySig    *ui.Signal[string]
	appDropSig     *ui.Signal[bool]
	appsSig        *ui.Signal[[]proto.AppInfo]
	relatedSig     *ui.Signal[[]proto.AppInfo]
	appsLoadedSig  *ui.Signal[bool]
	updateSig      *ui.Signal[int]
	updateStatus   *ui.Signal[string]
	updateInfo     *updateInfo
	tagDeleteSig   *ui.Signal[string]
	itemDeleteSig  *ui.Signal[int64]
	editItemSig    *ui.Signal[int64]
	editTextSig    *ui.Signal[string]
	createItemSig  *ui.Signal[bool]
	newItemSig     *ui.Signal[string]
	tagDeleteOpen  *ui.Signal[bool]
	itemDeleteOpen *ui.Signal[bool]
	deleteDontAsk  *ui.Signal[bool]
	editItemOpen   *ui.Signal[bool]
	createItemOpen *ui.Signal[bool]
	blurHold       bool
}

func New(send func(proto.Msg) error) *Panel {
	// ui-common 的默认值按 WinPaste 原版的 Fluent 令牌调一遍：面板里凡是
	// 用库里组件的地方（SearchField 的圆角、IconButton 的尺寸、Tip 的字号）
	// 都跟着走，不用一处处传。
	st := fluent.Default()
	st.Font = fontStack
	st.ControlRadius = 4
	st.IconButtonSize = 29
	st.IconSize = 16
	fluent.Use(st)

	p := &Panel{
		send:          send,
		cat:           "clipboard",
		clipboard:     true,
		screenCapture: true,
		thumbs:        map[any]*ui.Bitmap{},
		settings:      map[string]string{},
		openGroups:    map[string]bool{"通用": true, "外观": true, "剪贴板": true},
		settingsPane:  "常规设置",
	}
	p.listSig = ui.NewSignalFunc([]proto.Item(nil), nil)
	p.querySig = ui.NewSignal("")
	p.catSig = ui.NewSignal("clipboard")
	p.modeSig = ui.NewSignal("")
	p.chosenSig = ui.NewSignal(0)
	p.kbSig = ui.NewSignal(false)
	p.pinSig = ui.NewSignal(false)
	p.pinnedExpandSig = ui.NewSignal(false)
	p.queueSig = ui.NewSignalFunc([]int64(nil), nil)
	p.toastSig = ui.NewSignal("")
	p.editSig = ui.NewSignal(int64(0))
	p.revealSig = ui.NewSignalFunc(map[int64]bool{}, nil)
	p.searchOpenSig = ui.NewSignal(false)
	p.tagsSig = ui.NewSignalFunc(map[string]int{}, nil)
	p.tagColorsSig = ui.NewSignalFunc(map[string]string{}, nil)
	p.tagItemsSig = ui.NewSignalFunc([]proto.Item(nil), nil)
	p.tagQuerySig = ui.NewSignal("")
	p.renameSig = ui.NewSignal("")
	p.confirmSig = ui.NewSignal(false)
	p.storageSig = ui.NewSignal(storageState{})
	p.cleanupSig = ui.NewSignal(false)
	p.cleanupList = ui.NewSignalFunc([]proto.Item(nil), nil)
	p.settingsVer = ui.NewSignal(0)
	p.tagsVer = ui.NewSignal(0)
	p.showGen = ui.NewSignal(0)
	p.widthSig = ui.NewSignal(width)
	p.searchFocus = ui.NewSignal(1)
	p.tagFocus = ui.NewSignal(1)
	p.appModalSig = ui.NewSignal("")
	p.appQuerySig = ui.NewSignal("")
	p.appDropSig = ui.NewSignal(false)
	p.appsSig = ui.NewSignalFunc([]proto.AppInfo(nil), nil)
	p.relatedSig = ui.NewSignalFunc([]proto.AppInfo(nil), nil)
	p.appsLoadedSig = ui.NewSignal(false)
	p.updateSig = ui.NewSignal(0)
	p.updateStatus = ui.NewSignal("")
	p.tagDeleteSig = ui.NewSignal("")
	p.itemDeleteSig = ui.NewSignal(int64(0))
	p.editItemSig = ui.NewSignal(int64(0))
	p.editTextSig = ui.NewSignal("")
	p.createItemSig = ui.NewSignal(false)
	p.newItemSig = ui.NewSignal("")
	p.tagDeleteOpen = ui.NewSignal(false)
	p.itemDeleteOpen = ui.NewSignal(false)
	p.deleteDontAsk = ui.NewSignal(false)
	p.editItemOpen = ui.NewSignal(false)
	p.createItemOpen = ui.NewSignal(false)
	return p
}

// Build creates the hidden panel window.
func (p *Panel) Build() *mygo.Window {
	p.win = mygo.NewWindow(mygo.WindowOptions{
		Title:        "WinPaste",
		Panel:        true,
		Hidden:       true,
		Frameless:    true,
		CornerRadius: 8,
		Width:        width,
		Height:       height,
		// 原版面板可拖动、可调整大小（resizable: true + 顶部拖动区）。
		DisableResize: false,
		Content:       ui.View(p.view),
	})
	p.win.OnClose(func(e *mygo.CloseEvent) {
		if Quitting() {
			return
		}
		e.PreventDefault()
		p.Hide(false)
	})
	if os.Getenv("WINPASTE_UI_NOBLUR") == "" {
		p.win.OnBlur(func() {
			// 顶栏的图钉把面板钉住：失焦不隐藏，和原版的窗口置顶一致。
			if !p.pinSig.Peek() && !p.blurHold {
				p.Hide(true)
			}
		})
	}
	// 窗口真正映射之后再要一次焦点：Show() 里那次发生在映射前，Windows 会把
	// 用户按下的第一个键当作"激活窗口"吞掉，表现就是 Win+V 后第一下 ↓ 没反应。
	p.win.OnShow(func() {
		time.AfterFunc(40*time.Millisecond, func() {
			mygo.RunOnMain(func() {
				// 40ms 内又关掉了（点一下立刻失焦/按 Esc）就不要再抢焦点，
				// 否则焦点会从一个已经隐藏的窗口跳回来。
				if p.win == nil || !p.win.IsVisible() {
					return
				}
				p.win.Focus()
			})
		})
	})
	// 调整大小写回设置，下次弹出保持同一尺寸（原版的 app.window_width/height）。
	p.win.OnResize(func() {
		if p.win == nil {
			return
		}
		w, h := p.win.Size()
		if w > 0 && h > 0 {
			p.widthSig.Set(w)
			_ = p.send(proto.Msg{T: "resize", W: w, H: h})
		}
		// 拖动 resize 时 Windows 可能用自己的非客户区计算，把窗口顶部边框
		// 留在客户区外（内容整体下移、上方一条白带）。发现顶边被让出去就
		// 立刻重算一次，收尾时再兜一次。
		p.repairFrame()
		p.refreshFrameSoon()
	})
	return p.win
}

// EnsureWindow creates the native window on first use. Building at startup
// loads the renderer, fonts and GPU resources even when the user never opens
// the panel, so the host keeps only the tray alive until Win+V is pressed.
func (p *Panel) EnsureWindow() {
	if p.win == nil {
		p.Build()
	}
}

// repairFrame gives the top border back to the client area right after a
// resize drops it: the panel moves up at once instead of showing a blank strip
// above its content until the drag settles. It runs inside OnResize, so the
// frame change it triggers re-enters here and is skipped.
func (p *Panel) repairFrame() {
	if p.repairingFrame || p.win == nil {
		return
	}
	hwnd := p.win.NativeHandle()
	if !winframe.ClientOffTop(hwnd) {
		return
	}
	p.repairingFrame = true
	defer func() { p.repairingFrame = false }()
	winframe.Refresh(hwnd)
}

// refreshFrameSoon debounces the frame refresh of a resize drag, which fires
// OnResize many times a second, then repairs the frame once it settles.
func (p *Panel) refreshFrameSoon() {
	gen := p.resizeGen.Add(1)
	time.AfterFunc(120*time.Millisecond, func() {
		mygo.RunOnMain(func() {
			if p.win == nil || p.resizeGen.Load() != gen {
				return
			}
			winframe.Refresh(p.win.NativeHandle())
		})
	})
}

// Show pops the panel with a fresh snapshot.
// SetCapabilities records which optional features the engine was built with.
// Unknown caps stay true so an older engine cannot hide working UI.
func (p *Panel) SetCapabilities(clipboard, screenCapture bool) {
	p.clipboard = clipboard
	p.screenCapture = screenCapture
}

func (p *Panel) SetAdmin(admin bool) { p.admin = admin }

func (p *Panel) SetDevMode(dev bool) { p.devMode = dev }

func (p *Panel) Show(items []proto.Item, total int, dark bool, compact bool, appSearch bool, queue []int64) {
	p.appSearch = appSearch
	p.EnsureWindow()
	p.lifeGen.Add(1)
	p.all = items
	p.total = total
	p.query = ""
	p.querySig.Set("")
	p.cat = "clipboard"
	p.catSig.Set("clipboard")
	p.chosen = 0
	p.chosenSig.Set(0)
	p.kbMode = false
	p.kbSig.Set(false)
	p.loadingMore = false
	p.searchSeq++
	p.resetTransientUI()
	// 原版 window-shown 会把设置/标签视图关掉，回到列表。
	p.mode = ""
	p.modeSig.Set("")
	p.setEditing(0)
	p.dark = dark
	p.compact = compact
	p.queue = queue
	p.queueSig.Set(append([]int64(nil), queue...))
	p.filter()
	p.showGen.Update(func(v int) int { return v + 1 })
	if dark {
		mygo.Theme.SetSource(mygo.ThemeDark)
	} else {
		mygo.Theme.SetSource(mygo.ThemeLight)
	}
	// 定位交给 UI 进程：mygo 的屏幕坐标和窗口坐标都是 DIP，跨 DPI 一致；
	// 引擎那边只有物理像素，换算反而容易错。
	p.placePanel()
	// Grab the desktop under the panel while it is still hidden: BitBlt would
	// capture the panel itself otherwise. A resize only stretches this grab,
	// which a heavy blur hides.
	if micaEnabled() && !p.win.IsVisible() {
		p.backdrop = backdropOf(p.win.NativeHandle())
		if p.backdrop == nil {
			log.Printf("panel: mica backdrop unavailable")
		} else {
			w, h := p.backdrop.Size()
			log.Printf("panel: mica backdrop %dx%d", w, h)
		}
	}
	p.visible = true
	p.win.Show()
	p.win.Focus() // 键盘焦点必须落在面板窗口上，否则方向键/回车还给原应用
	p.refreshFrameSoon()

	log.Printf("panel: show -> visible=%v", p.win.IsVisible())

	// Inspection hook: render the same view offscreen with the real data, so a
	// transparent panel can still be looked at in a PNG.
	if out := os.Getenv("WINPASTE_UI_DUMP"); out != "" {
		p.dump(out)
	}
}

// resetTransientUI closes anything left open when the panel was last hidden:
// a confirm dialog or cleanup mode surviving into the next popup looks like a
// stuck UI. It also drops the per-session "ignore storage warning" state.
func (p *Panel) resetTransientUI() {
	p.confirm = nil
	p.confirmDo = nil
	p.confirmSig.Set(false)
	p.tagDeleteSig.Set("")
	p.itemDeleteSig.Set(0)
	p.editItemSig.Set(0)
	p.createItemSig.Set(false)
	p.tagDeleteOpen.Set(false)
	p.itemDeleteOpen.Set(false)
	p.deleteDontAsk.Set(false)
	p.editItemOpen.Set(false)
	p.createItemOpen.Set(false)
	p.appModalSig.Set("")
	if p.updateInfo != nil {
		p.updateInfo = nil
		p.updateSig.Update(func(v int) int { return v + 1 })
	}
	p.cleanupSig.Set(false)
	p.cleanupList.Set(nil)
	p.searchOpenSig.Set(false)
	p.settingsPane = "常规设置"
	p.blurHold = false
}

type popupAnchor uint8

const (
	popupAtCaret popupAnchor = iota
	popupAtMouse
	popupAtCenter
)

func (p *Panel) popupAnchor() popupAnchor {
	if p.settings["app.follow_caret"] == "true" {
		return popupAtCaret
	}
	if p.settings["app.follow_mouse"] != "false" {
		return popupAtMouse
	}
	return popupAtCenter
}

// placePanel puts the panel at the configured anchor: centered on the current
// display, or just below-right of the pointer, flipped and clamped to the
// work area.
func (p *Panel) placePanel() {
	// 用实际窗口尺寸：面板可调整大小，不能用写死的 352x420。
	w, h := width, height
	if p.win != nil {
		w, h = p.win.Size()
	}
	pt := mygo.Screen.CursorScreenPoint()
	d := mygo.Screen.DisplayNearestPoint(pt)
	pos := panelPlacement(p.popupAnchor(), pt, d, w, h)
	p.win.SetPosition(pos.X, pos.Y)
}

func panelPlacement(anchor popupAnchor, pt mygo.Point, d mygo.Display, w, h int) mygo.Point {
	wa := d.WorkArea
	if anchor == popupAtCenter {
		b := d.Bounds
		x := b.X + (b.Width-w)/2
		y := b.Y + (b.Height-h)/2
		// 任务栏/停靠栏占掉的区域不能盖住面板，极端小屏时也保持可见。
		x = max(wa.X, min(x, wa.X+wa.Width-w))
		y = max(wa.Y, min(y, wa.Y+wa.Height-h))
		return mygo.Point{X: x, Y: y}
	}
	x := pt.X + 12
	y := pt.Y + 12
	if x+w > wa.X+wa.Width {
		x = pt.X - w - 12
	}
	if y+h > wa.Y+wa.Height {
		y = pt.Y - h - 12
	}
	x = max(wa.X, min(x, wa.X+wa.Width-w))
	y = max(wa.Y, min(y, wa.Y+wa.Height-h))
	return mygo.Point{X: x, Y: y}
}

// ApplySize 应用引擎存下来的面板尺寸。原版 minWidth 250 / minHeight 300。
func (p *Panel) ApplySize(w, h int) {
	if p.win == nil {
		return
	}
	p.win.SetMinimumSize(250, 300)
	p.widthSig.Set(w)
	if w >= 250 && h >= 300 {
		p.win.SetSize(w, h)
	}
}

// Dump renders the panel offscreen to a PNG. Call it on the main thread.
func (p *Panel) Dump(out string) { p.dump(out) }

// SetWidth records the render width for views that adapt to it (settings and
// dialogs) without touching a real window; used by the offscreen demo.
func (p *Panel) SetWidth(w int) { p.widthSig.Set(w) }

// dump renders the panel offscreen to a PNG.
func (p *Panel) dump(out string) {
	scale := float32(2)
	if os.Getenv("WINPASTE_UI_DUMP_1X") != "" {
		scale = 1.0
	}
	img := ui.Render(p.view, width, height, scale)
	f, err := os.Create(out)
	if err != nil {
		log.Printf("panel: dump: %v", err)
		return
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		log.Printf("panel: dump: %v", err)
		return
	}
	log.Printf("panel: dumped %s mode=%q cat=%q", out, p.mode, p.cat)
}

// View draws the panel; exported for offscreen rendering in the dev demo.
func (p *Panel) View() { p.view() }

// SetDark picks the palette when no engine sends one (demo rendering).
func (p *Panel) SetDark(dark bool) {
	p.dark = dark
	p.showGen.Update(func(v int) int { return v + 1 })
}

func (p *Panel) view() {
	ui.DynamicOn(func() int { return p.showGen.Get() }, func(int) {
		pal := p.palette()
		ui.Column().Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Radius(8),
			s.Background(pal.surface),
			s.BorderWidth(1), s.BorderColor(pal.border),
			s.Font(fontStack),
		).Children(func() {
			if p.backdrop != nil {
				ui.Image(p.backdrop).Fit(ui.Cover).Style(
					s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0), s.Radius(8))
			}
			if micaEnabled() {
				alpha := float32(0.85)
				if raw := os.Getenv("WINPASTE_UI_MICA_ALPHA"); raw != "" {
					if v, err := strconv.ParseFloat(raw, 32); err == nil {
						alpha = max(0, min(1, float32(v)))
					}
				}
				tint := s.RGBA(255, 255, 255, alpha)
				if p.dark {
					tint = s.RGBA(32, 32, 32, alpha)
				}
				ui.Box().Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Right(0), s.Bottom(0),
					s.Radius(8), s.Background(tint))
			}
			p.shortcuts()
			ui.DynamicOn(func() string { return p.modeSig.Get() }, func(mode string) {
				p.header(pal, mode)
			})
			ui.DynamicOn(func() string {
				st := p.storageSig.Get()
				cleanup := p.cleanupSig.Get()
				return fmt.Sprintf("%v|%v|%d|%d|%d", p.modeSig.Get() == "", cleanup,
					st.total, st.limit, st.deletable)
			}, func(string) {
				if p.mode != "" || p.storageOff {
					return
				}
				if p.cleanupSig.Peek() {
					p.storageBar(pal, true)
				} else if p.storageNear() {
					p.storageBar(pal, false)
				}
			})
			ui.Show(func() bool { return p.modeSig.Get() == "settings" },
				func() { p.settingsView(pal) },
				func() {
					ui.Show(func() bool { return p.modeSig.Get() == "tags" },
						func() { p.tagsView(pal) },
						func() { p.listView(pal) })
				})
			p.overlays(pal)
		})
	})
}

func (p *Panel) shortcuts() {
	ui.Shortcut(0, ui.KeyEscape, func() {
		if p.closeTopModal() {
			return
		}
		if p.mode != "" {
			// 设置/标签视图：原版的 overlay 分支——Esc 直接关窗口。
			p.Hide(true)
			return
		}
		if p.editSig.Peek() != 0 {
			p.setEditing(0)
		} else if p.query != "" {
			p.querySig.Set("")
		} else {
			p.Hide(true)
		}
	})
	ui.Shortcut(0, ui.KeyTab, func() {
		if p.mode == "tags" {
			p.focusTagSearch()
		} else if p.mode == "" {
			p.focusSearch()
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyF, func() {
		if p.mode == "tags" {
			p.focusTagSearch()
		} else if p.mode == "" {
			p.focusSearch()
		}
	})
	ui.Shortcut(0, ui.KeySlash, func() {
		if p.mode == "" {
			p.focusSearch()
		}
	})
	ui.Shortcut(0, ui.KeyDown, func() {
		if p.mode == "" && p.arrowKeys() {
			p.choose(p.chosen + 1)
		}
	})
	ui.Shortcut(0, ui.KeyUp, func() {
		if p.mode == "" && p.arrowKeys() {
			p.choose(p.chosen - 1)
		}
	})
	// Shift+Enter 只复制不粘贴；Alt+Enter 按富文本粘贴。
	ui.Shortcut(ui.Shift, ui.KeyEnter, func() {
		if p.mode == "" {
			p.copyCurrent()
		}
	})
	ui.Shortcut(ui.Alt, ui.KeyEnter, func() {
		if p.mode == "" {
			p.paste(p.chosen, "rich")
		}
	})
	ui.Shortcut(0, ui.KeyEnter, func() {
		if p.mode != "" {
			return
		}
		// 列表为空但有搜索词时，用 Bing 搜它（原版 launchBrowserSearch）。
		if len(p.shown) == 0 && strings.TrimSpace(p.query) != "" {
			_ = p.send(proto.Msg{T: "browse_search", Q: p.query})
			return
		}
		p.paste(p.chosen, "plain")
	})
	ui.Shortcut(ui.Cmd, ui.KeyC, func() {
		if p.mode == "" {
			p.copyCurrent()
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyP, func() {
		if p.mode == "" {
			p.pinCurrent()
		}
	})
	ui.Shortcut(ui.Cmd, ui.KeyDelete, func() {
		if p.mode == "" {
			p.deleteCurrent()
		}
	})
}

// pulseFocus asks a FocusBind signal to take the focus: 0 focuses its input,
// then 1 rearms it for the next request (a non-zero value moves nothing).
func (p *Panel) pulseFocus(sig *ui.Signal[int]) {
	sig.Set(0)
	time.AfterFunc(60*time.Millisecond, func() {
		mygo.RunOnMain(func() { sig.Set(1) })
	})
}

func (p *Panel) focusSearch() { p.pulseFocus(p.searchFocus) }

func (p *Panel) focusTagSearch() { p.pulseFocus(p.tagFocus) }

func (p *Panel) settingOn(key string, def bool) bool {
	v, ok := p.settings[key]
	if !ok {
		return def
	}
	return v == "true"
}

func (p *Panel) tagEnabled() bool { return p.settingOn("app.tag_manager_enabled", true) }

func (p *Panel) stickyEnabled() bool { return p.settingOn("app.sticky_enabled", false) }

func (p *Panel) autoHideTags() bool { return p.settingOn("app.auto_hide_tags", false) }

func (p *Panel) pinnedCollapsed() bool { return p.settingOn("app.pinned_collapsed", false) }

func (p *Panel) arrowKeys() bool { return p.settingOn("app.arrow_key_selection", true) }

func (p *Panel) searchVisible() bool {
	if strings.TrimSpace(p.querySig.Get()) != "" {
		return true
	}
	return p.settingOn("app.show_search_box", true)
}

// searchVisiblePeek is the build-time read used inside DynamicOn callbacks,
// whose key already tracks searchVisible.
func (p *Panel) searchVisiblePeek() bool {
	if strings.TrimSpace(p.querySig.Peek()) != "" {
		return true
	}
	return p.settingOn("app.show_search_box", true)
}

// header is the original header-top: search box plus the window pin, the tag
// manager and the settings buttons. In settings mode it shows the back button
// and the title instead, as AppHeader.tsx does.
func (p *Panel) header(pal palette, mode string) {
	if mode == "settings" || mode == "tags" {
		// header { padding: 16px 0 } + .header-top min-height 32 → 65px with the
		// divider, which is what the settings baseline shows.
		ui.Row().Style(s.Padding(16, 16), s.Gap(8), s.Height(64), s.Align(s.Center)).DragWindow().Children(func() {
			p.headerButton(pal, backIcon, "返回", false, func() { p.setMode("") })
			if mode == "tags" {
				p.tagSearchRow(pal)
			} else {
				ui.Text("设置").Style(s.FontSize(14), s.FontWeight(600), s.TextColor(pal.text), s.Grow(1))
			}
			// 原版在设置/标签视图下仍保留图钉和关闭按钮。
			ui.Dynamic(func() {
				p.headerButton(pal, pinIcon, "固定", p.pinSig.Get(), p.togglePin)
			})
		})
		ui.Box().Style(s.Height(1), s.Background(pal.divider))
		return
	}

	ui.Column().Style(s.Background(pal.toolbar)).Children(func() {
		ui.Row().Style(s.Padding(16, 16, 0, 16), s.Gap(8), s.Align(s.Center)).DragWindow().Children(func() {
			ui.DynamicOn(func() string { return p.catSig.Get() }, func(cat string) {
				ui.DynamicOn(func() bool { return p.searchVisible() }, func(show bool) {
					if !show {
						return
					}
					p.searchRow(pal, cat)
				})
			})
			// 原版：右侧三个按钮在独立容器里，gap 4px。
			ui.Dynamic(func() {
				active := p.pinSig.Get()
				ui.Row().Style(s.Gap(4)).Children(func() {
					p.headerButton(pal, pinIcon, "固定", active, p.togglePin)
					if p.tagEnabled() {
						p.headerButton(pal, tagIcon, "标签管理", false, p.OpenTags)
					}
					p.headerButton(pal, gearIcon, "设置", false, p.OpenSettings)
				})
			})
		})
		ui.DynamicOn(func() string {
			return fmt.Sprintf("%v|%d", p.searchVisible(), p.settingsVer.Get())
		}, func(string) {
			// DynamicOn 的 key 已经读了 searchVisible，这里只取构建时的值。
			if !p.searchVisiblePeek() {
				return
			}
			// header 的 gap 8px：搜索行与 .search-container 之间。
			ui.Box().Style(s.Height(8))
			p.chips(pal)
			ui.Box().Style(s.Height(15))
		})
	})
	// header { border-bottom: 1px solid var(--line-strong); }
	ui.Box().Style(s.Height(1), s.Background(pal.divider))

	// 悬停/选中时展开标签筛选下拉，原版是点搜索框弹出的标签列表。
	ui.Show(func() bool {
		return p.searchOpenSig.Get() && len(p.tagsSig.Get()) > 0 && strings.TrimSpace(p.querySig.Get()) == ""
	}, func() {
		p.tagDropdown(pal)
	})
}

func (p *Panel) searchRow(pal palette, cat string) {
	ph := "搜索剪贴板..."
	if cat == "apps" {
		ph = "搜索应用..."
	} else if cat == "files" {
		ph = "搜索文件..."
	}
	icon := clipIcon
	if cat == "apps" {
		icon = gridIcon
	} else if cat == "files" {
		icon = filesIcon
	}
	ui.Row().Style(s.Grow(1), s.Align(s.Center)).Children(func() {
		// 原版是 .search-input：高 33、圆角 4、内距 6/12、字号 13、1px 边框。
		// 图标按原版 AppHeader 在 clipboard / grid / file-search 之间切换。
		ui.Box().Style(s.Grow(1), s.Position(s.Relative), s.Height(33)).Children(func() {
			in := ui.TextInput(p.querySig)
			in.Placeholder(ph).Label("搜索剪贴板")
			in.OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter {
					if len(p.shown) == 0 && strings.TrimSpace(p.query) != "" {
						_ = p.send(proto.Msg{T: "browse_search", Q: p.query})
						return true
					}
					p.paste(p.chosen, "plain")
					return true
				}
				return false
			})
			// 原版：点进搜索框且没输入时，弹出标签筛选下拉；失焦 200ms 后关闭。
			in.OnFocus(func(focused bool) {
				if focused {
					p.searchOpenSig.Set(true)
					return
				}
				time.AfterFunc(200*time.Millisecond, func() {
					mygo.RunOnMain(func() { p.searchOpenSig.Set(false) })
				})
			})
			in.OnClick(func() { p.searchOpenSig.Set(true) })
			in.Style(s.Width(s.Fill), s.Height(33), s.Padding(0, 12, 0, 30), s.Radius(4),
				s.Background(pal.inputBg), s.BorderWidth(1), s.BorderColor(pal.inputBorder),
				s.FontSize(13), s.TextColor(pal.text),
				animateColors(),
				s.Focused(s.BorderColor(pal.accent)))
			in.FocusBind(p.searchFocus, 0)
			ui.Icon(icon).Style(s.Position(s.Absolute), s.Left(12), s.Top(9.5),
				s.FontSize(14), s.TextColor(pal.muted))
			ui.Watch(func() string { return p.querySig.Get() }, func(v, prev string) {
				if v != p.query {
					p.query = v
					p.onQueryChanged()
				}
			})
		})
	})
}

// tagSearchRow is the tag manager's header field: the same .search-input as
// the clipboard search, with a tag icon and Enter to create.
func (p *Panel) tagSearchRow(pal palette) {
	ui.Box().Style(s.Grow(1), s.Position(s.Relative), s.Height(33)).Children(func() {
		in := ui.TextInput(p.tagQuerySig)
		in.Placeholder("查找或创建...").Label("查找或创建标签")
		in.OnSubmit(func() {
			raw := strings.TrimSpace(p.tagQuerySig.Peek())
			if raw == "" {
				return
			}
			// 原版：先精确匹配已有标签（忽略大小写）并载入，没有才新建。
			for name := range p.tagsInfo {
				if strings.EqualFold(name, raw) {
					p.tagQuerySig.Set("")
					p.selectTag(name)
					return
				}
			}
			_ = p.send(proto.Msg{T: "tag_create", Q: raw})
			p.tagQuerySig.Set("")
		})
		in.Style(s.Width(s.Fill), s.Height(33), s.Padding(0, 12, 0, 30), s.Radius(4),
			s.Background(pal.inputBg), s.BorderWidth(1), s.BorderColor(pal.inputBorder),
			s.FontSize(13), s.TextColor(pal.text),
			animateColors(),
			s.Focused(s.BorderColor(pal.accent)))
		in.FocusBind(p.tagFocus, 0)
		ui.Icon(tagIcon).Style(s.Position(s.Absolute), s.Left(12), s.Top(9.5),
			s.FontSize(14), s.TextColor(pal.muted))
	})
}

func (p *Panel) tagDropdown(pal palette) {
	ui.Row().Style(s.Padding(0, 10, 4, 10),
		animateReveal(), s.Enter(s.Opacity(0), s.Y(-4)), s.Exit(s.Opacity(0), s.Y(-4))).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Padding(10, 12), s.Radius(4),
			s.Background(pal.surface), s.BorderWidth(1), s.BorderColor(pal.cardBorder)).Children(func() {
			ui.Text("标签").Style(s.FontSize(10), s.FontWeight(600), s.TextColor(pal.faint))
			ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
				ui.Dynamic(func() {
					for tag, count := range p.tagsSig.Get() {
						tag, count := tag, count
						chip := ui.Row().Style(s.Padding(2, 6), s.Gap(4), s.Radius(4),
							s.Align(s.Center), s.Background(tagColor(tag, pal.surface)), s.NoShrink(true),
							s.Hover(s.Background(blend(s.RGBA(0, 0, 0, 1), tagColor(tag, pal.surface), 0.15))),
							animateColors())
						chip.Children(func() {
							ui.Text(tag).Style(s.FontSize(10), s.TextColor(s.RGBA(255, 255, 255, 1)))
							ui.Text(strconv.Itoa(count)).Style(s.FontSize(9), s.TextColor(s.RGBA(255, 255, 255, 0.7)))
						})
						chip.OnClick(func() {
							p.searchOpenSig.Set(false)
							p.querySig.Set("tag:" + tag)
						})
					}
				})
			})
		})
	})
}

// headerButton 是 .btn-icon：29×29、圆角 4、白底 + 1px 边框 + shadow-xs。
// 悬停底色与 tooltip 走 ui-common（DressIconButton / Tip），尺寸和圆角覆盖成原版的值。
func (p *Panel) headerButton(pal palette, icon *ui.SVG, tip string, active bool, fn func()) {
	bg, border, ink := pal.card, pal.buttonBorder, pal.muted
	hover := pal.cardHover
	if active {
		bg, border, ink = pal.accent, pal.accent, pal.accent
		hover = pal.accent
	}
	btn := ui.Row().Style(s.Align(s.Center), s.Justify(s.Center),
		s.Background(bg), s.BorderWidth(1), s.BorderColor(border))
	// .btn-icon { box-shadow: var(--button-shadow) } = shadow-xs
	if p.dark {
		btn.Style(s.Shadow(s.BoxShadow{Y: 4, Blur: 10, Color: s.RGBA(0, 0, 0, 0.2)}))
	} else {
		btn.Style(s.Shadow(s.BoxShadow{Y: 2, Blur: 4, Color: s.RGBA(0, 0, 0, 0.04)}))
	}
	hov := ui.NewSignal(false)
	btn.OnHover(hov.Set)
	btn.Children(func() {
		if active {
			ink = s.RGBA(255, 255, 255, 1)
			if p.dark {
				ink = s.RGBA(0, 0, 0, 1)
			}
		}
		fluent.HoverIcon(icon, iconMotion(icon), hov.Get).Style(s.FontSize(16), s.TextColor(ink))
	})
	btn = fluent.DressIconButton(btn, fluent.IconAction{
		Key:    tip,
		Active: active,
		Side:   29,
		Radius: 4,
		Tip:    tip,
		Hover:  hover,
	})
	btn.OnClick(fn)
	fluent.TipBottom(btn, tip)
}

// iconMotion 对齐 webview 的 ICON_MOTIONS：会转的按对称角转，有方向的推一下，
// 其余统一胀一下。图标按钮只负责把宿主信号接进 HoverIcon，轨迹本身在 ui-common。
func iconMotion(icon *ui.SVG) fluent.IconMotion {
	switch icon {
	case backIcon:
		return fluent.IconNudge(-2, 0)
	case chevronRightIcon:
		return fluent.IconNudge(2, 0)
	case pinIcon, pinOffIcon:
		return fluent.IconSwing(-18)
	case gearIcon:
		return fluent.IconSpin(-60)
	case rotateIcon:
		return fluent.IconSpin(360)
	case trashIcon:
		return fluent.IconSwing(-10)
	default:
		return fluent.IconPop()
	}
}

// chips is the category row; it scrolls horizontally like the original.
func (p *Panel) chips(pal palette) {
	ui.ScrollView().Style(s.Direction(s.Horizontal), s.Overflow(s.ScrollX),
		s.Padding(4, 16, 0, 16)).Children(func() {
		// 原版这一行是固定 24px 高、垂直居中；chip 自身约 23px。
		// 原版 chips 行 gap:6px。
		ui.Row().Style(s.Gap(6), s.Height(24), s.Align(s.Center)).Children(func() {
			for _, cat := range categories {
				cat := cat
				// 引擎裁掉 clipboard feature 时，分类行整体收起。
				if !p.clipboard {
					continue
				}
				// Everything 不可用时原版不显示应用/文件搜索两个分类。
				if (cat.key == "apps" || cat.key == "files") && !p.appSearch {
					continue
				}
				// chipStyle: padding 4px 8px, fontSize 11, radius 4, opacity .7
				chip := ui.Row().Style(s.Padding(4, 8), s.Gap(4), s.Radius(4), s.NoShrink(true),
					s.BorderWidth(1), s.Align(s.Center), animateColors(),
					s.Dynamic(func() s.Attr {
						if p.catSig.Get() == cat.key {
							return s.Of(s.Background(pal.accent), s.BorderColor(pal.accent), s.Opacity(1))
						}
						return s.Of(s.Background(pal.chip), s.BorderColor(pal.buttonBorder),
							s.Opacity(0.7), s.Hover(s.Opacity(1)))
					}))
				chip.Children(func() {
					col := func() s.Color {
						if p.catSig.Get() == cat.key {
							if p.dark {
								return s.RGBA(0, 0, 0, 1)
							}
							return s.RGBA(255, 255, 255, 1)
						}
						return pal.chipText
					}
					if cat.icon != nil {
						ui.Icon(cat.icon).Style(s.FontSize(12), animateColors(), s.TextColor(col))
					}
					ui.Text(cat.label).Style(s.FontSize(11), s.FontWeight(500), animateColors(), s.TextColor(col),
						s.SingleLine(true), s.FixedLineHeight(13))
				})
				chip.OnClick(func() {
					p.selectCat(cat.key)
				})
			}
		})
	})
}

func (p *Panel) listView(pal palette) {
	ui.Box().Style(s.Height(20))

	if p.pinnedCollapsed() && p.pinnedCountVisible() > 0 {
		n := p.pinnedCountVisible()
		row := ui.Row().Style(s.Margin(0, 0, 8, 0), s.Padding(6, 12), s.Gap(6),
			s.Align(s.Center), s.Cursor(s.CursorPointer))
		row.Children(func() {
			ui.Text("▶").Style(s.FontSize(9), s.TextColor(pal.muted),
				animateReveal(),
				s.Dynamic(func() s.Attr {
					if p.pinnedExpandSig.Get() {
						return s.Rotate(90)
					}
					return s.Rotate(0)
				}))
			ui.Text(fmt.Sprintf("置顶记录 (%d)", n)).Style(s.FontSize(11), s.FontWeight(700),
				s.TextColor(pal.muted))
		})
		row.OnClick(func() {
			p.pinnedExpandSig.Set(!p.pinnedExpandSig.Peek())
			p.chosen = 0
			p.chosenSig.Set(0)
			p.filter()
		})
	}

	list := ui.List(p.listSig, itemKey, func(it proto.Item, r ui.ListRow) {
		p.card(pal, it, r)
	}).
		NearEnd(4).
		EndReached(func(int) { p.loadMore() })
	list.Style(s.Grow(1))
	list.ScrollbarStyle(p.scrollbarStyle())
	p.listEl = list
	list.Children(func() { p.emptyState(pal) })

	// .list-status-bar：底部条目数，22px 高、11px、0.5 透明度（无分隔线）。
	ui.Row().Style(s.Height(22), s.Width(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Text(func() string { return fmt.Sprintf("%d 项", len(p.listSig.Get())) }).
			Style(s.FontSize(11), s.Opacity(0.5), s.TextColor(pal.text))
	})
}

func (p *Panel) pinnedCountVisible() int {
	n := 0
	for _, it := range p.all {
		if it.Pinned && p.inCategory(it) {
			n++
		}
	}
	return n
}

func (p *Panel) emptyState(pal palette) {
	// .empty-state：图标 40px / 0.2，标题 15px 粗体，说明 12px / 0.6
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		ui.Icon(clipIcon).Style(s.FontSize(40), s.Opacity(0.2))
		ui.Box().Style(s.Height(12))
		ui.Show(func() bool { return strings.TrimSpace(p.querySig.Get()) != "" }, func() {
			ui.Text("未找到相关记录").Style(s.FontSize(15), s.FontWeight(700), s.TextColor(pal.text))
			ui.Box().Style(s.Height(12))
			// .browser-search-btn
			btn := ui.Row().Style(s.Padding(8, 16), s.Gap(6), s.Radius(8),
				s.Background(pal.card), s.BorderWidth(1), s.BorderColor(pal.cardBorder), s.Align(s.Center),
				s.Hover(s.Background(pal.cardHover)), animateColors())
			btn.Children(func() {
				ui.Icon(searchIcon).Style(s.FontSize(14), s.TextColor(pal.text))
				ui.Text(func() string {
					return fmt.Sprintf("在浏览器中搜索 “%s”", p.querySig.Get())
				}).Style(s.FontSize(13), s.TextColor(pal.text), s.MaxLines(1))
			})
			btn.OnClick(func() {
				_ = p.send(proto.Msg{T: "browse_search", Q: p.querySig.Peek()})
			})
		}, func() {
			ui.Text("剪贴板已准备就绪").Style(s.FontSize(15), s.FontWeight(700), s.TextColor(pal.text))
			ui.Box().Style(s.Height(4))
			ui.Text("复制一点内容，记录就会出现在这里").Style(s.FontSize(12), s.Opacity(0.6), s.TextColor(pal.text))
		})
	})
}

func (p *Panel) overlays(pal palette) {
	// Toast：原版右下角浮出的短提示（.toast-item）。
	fluent.Toast(p.toastSig, fluent.ToastOptions{
		Style: fluent.ToastStyle{
			Fill: pal.text, Text: pal.surface,
			Margin: 12, PadX: 14, PadY: 8, Radius: 6, FontSize: 11.5,
		},
	})

	// 顺序粘贴队列条：原版 .queue-bar 固定在底部居中。
	ui.Show(func() bool { return len(p.queueSig.Get()) > 0 }, func() {
		ui.Overlay(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End), s.Align(s.Center),
				animateReveal(), s.Enter(s.Opacity(0), s.Y(8)), s.Exit(s.Opacity(0), s.Y(8))).Children(func() {
				ui.Row().Style(s.Margin(0, 0, 24, 0), s.Padding(10, 18), s.Gap(12), s.Radius(12),
					s.Background(pal.card), s.BorderWidth(1), s.BorderColor(pal.cardBorder), s.Align(s.Center)).Children(func() {
					ui.Box().Style(s.Width(32), s.Height(32), s.Radius(16), s.Background(pal.accent),
						s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						ui.Text(func() string { return strconv.Itoa(len(p.queueSig.Get())) }).
							Style(s.FontSize(14), s.FontWeight(700), s.TextColor(s.RGBA(255, 255, 255, 1)))
					})
					ui.Column().Style(s.Gap(2)).Children(func() {
						ui.Text("顺序粘贴").Style(s.FontSize(12), s.FontWeight(700), s.TextColor(pal.text))
						ui.Text("按顺序粘贴快捷键粘贴下一条，Esc 退出队列").Style(s.FontSize(9), s.TextColor(pal.faint))
					})
				})
			})
		})
	})

	// 需要确认的操作（清空历史等）。
	ui.DynamicOn(func() bool { return p.confirmSig.Get() }, func(open bool) {
		if open {
			p.confirmDialog()
		}
	})

	// 默认打开程序 / 检查更新 / 标签编辑弹窗。
	ui.DynamicOn(func() string { return p.appModalSig.Get() }, func(kind string) {
		if kind != "" {
			p.appSelectorModal(pal)
		}
	})
	ui.DynamicOn(func() int { return p.updateSig.Get() }, func(int) {
		if p.updateInfo != nil {
			p.updateModal(pal)
		}
	})
	p.tagModals(pal)
}

func (p *Panel) closeTopModal() bool {
	if p.tagDeleteOpen.Peek() {
		p.tagDeleteOpen.Set(false)
		p.tagDeleteSig.Set("")
		return true
	}
	if p.itemDeleteOpen.Peek() {
		p.itemDeleteOpen.Set(false)
		p.itemDeleteSig.Set(0)
		return true
	}
	if p.editItemOpen.Peek() {
		p.editItemOpen.Set(false)
		p.editItemSig.Set(0)
		return true
	}
	if p.createItemOpen.Peek() {
		p.createItemOpen.Set(false)
		p.createItemSig.Set(false)
		return true
	}
	if p.appModalSig.Peek() != "" {
		p.appModalSig.Set("")
		return true
	}
	if p.updateInfo != nil {
		p.updateInfo = nil
		p.updateSig.Update(func(v int) int { return v + 1 })
		return true
	}
	if p.tagDeleteSig.Peek() != "" {
		p.tagDeleteSig.Set("")
		return true
	}
	if p.itemDeleteSig.Peek() != 0 {
		p.itemDeleteSig.Set(0)
		return true
	}
	if p.editItemSig.Peek() != 0 {
		p.editItemSig.Set(0)
		return true
	}
	if p.createItemSig.Peek() {
		p.createItemSig.Set(false)
		return true
	}
	if p.confirmSig.Peek() {
		p.confirmSig.Set(false)
		p.confirm = nil
		p.confirmDo = nil
		return true
	}
	return false
}

// scrollbarStyle 复刻原版的滚动条：4px 宽、透明轨道、圆角、半透明滑块。
func (p *Panel) scrollbarStyle() ui.ScrollbarStyle {
	thumb := s.RGBA(255, 255, 255, 0.15)
	hover := s.RGBA(255, 255, 255, 0.25)
	if !p.dark {
		thumb = s.RGBA(0, 0, 0, 0.25)
		hover = s.RGBA(0, 0, 0, 0.40)
	}
	return ui.ScrollbarStyle{
		TrackWidth: 4,
		ThumbWidth: 4,
		Radius:     10,
		MinLength:  24,
		Track:      s.Transparent,
		Thumb:      thumb,
		Hover:      hover,
		Active:     hover,
	}
}

// contentWidth is the width available inside a card for an image. The panel
// can be resized, so it follows the window instead of the default width.
func (p *Panel) contentWidth() float32 {
	w := float32(width)
	if p.win != nil {
		if ww, _ := p.win.Size(); ww > 0 {
			w = float32(ww)
		}
	}
	return w - 2*8 - 2*8 - 2
}

func (p *Panel) thumb(it proto.Item) *ui.Bitmap {
	if bmp, ok := p.thumbs[it.ID]; ok {
		return bmp
	}
	bmp := p.bitmap(it.Thumb)
	if bmp != nil {
		p.thumbs[it.ID] = bmp
	}
	return bmp
}

// bitmap decodes a data URL into a bitmap, caching by the URL itself (app
// icons repeat across many rows). 缓存有上限：面板每次打开都会带一批新图，
// 无上限的话长驻内存会一直涨。
func (p *Panel) bitmap(dataURL string) *ui.Bitmap {
	if dataURL == "" {
		return nil
	}
	if bmp, ok := p.thumbs[dataURL]; ok {
		return bmp
	}
	if len(p.thumbs) >= 96 {
		p.thumbs = map[any]*ui.Bitmap{}
	}
	i := strings.IndexByte(dataURL, ',')
	if i < 0 {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(dataURL[i+1:])
	if err != nil {
		return nil
	}
	bmp, err := ui.DecodeBitmap(raw)
	if err != nil {
		log.Printf("panel: bitmap decode: %v", err)
		return nil
	}
	p.thumbs[dataURL] = bmp
	return bmp
}

// richSpans 解析并缓存富文本的样式段。
func (p *Panel) richSpans(it proto.Item) []ui.Span {
	if s, ok := p.richCache[it.ID]; ok {
		return s
	}
	if p.richCache == nil {
		p.richCache = map[int64][]ui.Span{}
	}
	if len(p.richCache) >= 256 {
		p.richCache = map[int64][]ui.Span{}
	}
	spans := htmlToSpans(it.Html, p.palette().text, 13)
	p.richCache[it.ID] = spans
	return spans
}

// dataURLBytes 取出 data URL 的 base64 负载。
func dataURLBytes(s string) []byte {
	i := strings.IndexByte(s, ',')
	if i < 0 {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(s[i+1:])
	if err != nil {
		return nil
	}
	return raw
}

// reorderPinned 把 fromID 拖到 toID 的位置，本地先更新再让引擎落库。
func (p *Panel) reorderPinned(fromID, toID int64) {
	if fromID == toID {
		return
	}
	from, to := -1, -1
	for i, it := range p.all {
		if it.ID == fromID {
			from = i
		}
		if it.ID == toID {
			to = i
		}
	}
	if from < 0 || to < 0 {
		return
	}
	it := p.all[from]
	p.all = append(p.all[:from], p.all[from+1:]...)
	p.all = append(p.all[:to], append([]proto.Item{it}, p.all[to:]...)...)

	ids := make([]int64, 0, len(p.all))
	for _, it := range p.all {
		if it.Pinned {
			ids = append(ids, it.ID)
		}
	}
	_ = p.send(proto.Msg{T: "reorder", IDs: ids})
	p.filter()
}

func (p *Panel) choose(i int) {
	if len(p.shown) == 0 {
		p.chosen = 0
		p.chosenSig.Set(0)
		return
	}
	p.chosen = max(0, min(i, len(p.shown)-1))
	p.kbMode = true
	p.kbSig.Set(true)
	p.chosenSig.Set(p.chosen)
	if p.listEl != nil {
		p.listEl.ScrollTo(p.chosen, 0)
	}
}

func (p *Panel) paste(i int, mode string) {
	if i < 0 || i >= len(p.shown) {
		return
	}
	p.pasteItem(p.shown[i], mode)
}

func (p *Panel) pasteItem(it proto.Item, mode string) {
	log.Printf("panel: paste id=%d mode=%s", it.ID, mode)
	// 图钉把面板钉住时保持打开（原版置顶窗口的粘贴行为），否则粘贴目标
	// 窗口拿不到焦点；引擎侧按 WINDOW_PINNED 把焦点还给目标应用。
	// Everything 搜出来的应用/文件没有库 id，直接启动或打开而不是粘贴。
	if isRemoteResult(it) {
		p.openItem(it)
		return
	}
	p.hideUnlessPinned()
	if err := p.send(proto.Msg{T: proto.TPaste, ID: it.ID, Mode: mode}); err != nil {
		fmt.Println("paste failed:", err)
	}
}

// isRemoteResult identifies installed apps and Everything file results. They
// have no clipboard row id, so clipboard-only actions must not be offered.
func isRemoteResult(it proto.Item) bool {
	return it.ID == 0 && it.Path != "" &&
		(it.Type == "app" || it.Type == "file" || it.Type == "folder")
}

func (p *Panel) openItem(it proto.Item) {
	if isRemoteResult(it) {
		if it.Type == "app" {
			_ = p.send(proto.Msg{T: "launch_app", Q: it.Path})
		} else {
			_ = p.send(proto.Msg{T: proto.TOpen, ID: 0, Q: it.Path})
		}
		return
	}
	if it.ID != 0 {
		_ = p.send(proto.Msg{T: proto.TOpen, ID: it.ID})
	}
}

func (p *Panel) copyCurrent() {
	if id := p.currentID(); id != 0 {
		p.hideUnlessPinned()
		_ = p.send(proto.Msg{T: proto.TCopy, ID: id})
	}
}

// hideUnlessPinned closes the panel for a paste/copy, but leaves it on screen
// while the window pin is on.
func (p *Panel) hideUnlessPinned() {
	if !p.pinSig.Peek() {
		p.Hide(false)
	}
}

func (p *Panel) pinCurrent() {
	if id := p.currentID(); id != 0 {
		_ = p.send(proto.Msg{T: proto.TPin, ID: id})
	}
}

func (p *Panel) deleteCurrent() {
	if id := p.currentID(); id != 0 {
		_ = p.send(proto.Msg{T: proto.TDelete, IDs: []int64{id}})
	}
}

// confirmDeleteItem asks before removing one entry from the panel list, so a
// stray click on the card's × does not destroy a record with no undo. Once
// the user checks "不再提醒" the confirmation is skipped for later deletes.
func (p *Panel) confirmDeleteItem(id int64) {
	if id == 0 {
		return
	}
	if p.settings[deleteConfirmSetting] == "false" {
		p.deleteTagItem(id)
		return
	}
	p.deleteDontAsk.Set(false)
	p.itemDeleteSig.Set(id)
	p.itemDeleteOpen.Set(true)
}

const deleteConfirmSetting = "app.delete_confirm"

func (p *Panel) deleteItemAfterConfirm(id int64, dontAsk bool) {
	if dontAsk {
		p.setValue(Setting{Key: deleteConfirmSetting}, "false")
	}
	p.itemDeleteOpen.Set(false)
	p.itemDeleteSig.Set(0)
	p.deleteDontAsk.Set(false)
	if id != 0 {
		p.deleteTagItem(id)
	}
}

func (p *Panel) currentID() int64 {
	if p.chosen < 0 || p.chosen >= len(p.shown) {
		return 0
	}
	return p.shown[p.chosen].ID
}

// onQueryChanged 把关键词交给引擎：原版就是后端全库搜索，本地只再套分类。
// 200ms 防抖，避免每敲一个字都查一次库。
func (p *Panel) onQueryChanged() {
	p.scheduleSearch(200 * time.Millisecond)
}

func (p *Panel) scheduleSearch(delay time.Duration) {
	q := p.query
	cat := p.cat
	p.searchSeq++
	seq := p.searchSeq
	p.loadingMore = false
	// 新关键词的第一条就是"最相关"：不回到第 0 条的话，选中项可能落在
	// 上一次结果的位置，回车粘贴到的不是搜索第一条。
	p.chosen = 0
	p.chosenSig.Set(0)
	p.kbMode = false
	p.kbSig.Set(false)
	if p.listEl != nil {
		p.listEl.ScrollTo(0, 0)
	}
	if p.searchDebounce != nil {
		p.searchDebounce.Stop()
	}
	run := func() {
		_ = p.send(proto.Msg{T: proto.TSearch, Q: q, Mode: cat, Seq: seq})
	}
	if delay <= 0 {
		run()
		return
	}
	p.searchDebounce = time.AfterFunc(delay, run)
}

// filter 只做分类过滤；内容匹配在引擎侧（全库 SQL / 标签 / Everything），
// 所以长文本超出预览的部分也能搜到，和原版一致。
func (p *Panel) filter() {
	base := p.all
	cleanup := p.cleanupSig.Peek()
	if cleanup {
		base = p.cleanupList.Peek()
	}
	q := strings.ToLower(strings.TrimSpace(p.query))
	out := make([]proto.Item, 0, len(base))
	for _, it := range base {
		if cleanup && q != "" && !strings.Contains(strings.ToLower(it.Preview+" "+it.Path), q) {
			continue
		}
		if !cleanup && it.Pinned && p.pinnedCollapsed() && !p.pinnedExpandSig.Peek() {
			continue
		}
		if p.inCategory(it) {
			out = append(out, it)
		}
	}
	p.shown = out
	if p.chosen >= len(p.shown) {
		p.chosen = max(0, len(p.shown)-1)
		p.chosenSig.Set(p.chosen)
	}
	p.listSig.Set(out)
}

func (p *Panel) inCategory(it proto.Item) bool {
	if p.cat == "" || p.cat == "clipboard" {
		return true
	}
	for _, cat := range categories {
		if cat.key != p.cat {
			continue
		}
		for _, k := range cat.kinds {
			if it.Type == k {
				return true
			}
		}
		return false
	}
	return true
}

func (p *Panel) loadMore() {
	// 搜索时不翻页（原版的无限滚动只在本地列表上）。
	if p.loadingMore || strings.TrimSpace(p.query) != "" || len(p.all) >= p.total {
		return
	}
	p.loadingMore = true
	_ = p.send(proto.Msg{T: "load_more", X: len(p.all)})
}

func (p *Panel) selectCat(key string) {
	old := p.cat
	p.cat = key
	p.catSig.Set(key)
	if isRemoteSearchCategory(old) != isRemoteSearchCategory(key) {
		p.all = nil
		p.total = 0
	}
	p.chosen = 0
	p.chosenSig.Set(0)
	p.kbMode = false
	p.kbSig.Set(false)
	p.searchOpenSig.Set(false)
	p.filter()
	p.scheduleSearch(0)
}

func isRemoteSearchCategory(cat string) bool {
	return cat == "apps" || cat == "files"
}

func (p *Panel) setMode(mode string) {
	p.mode = mode
	p.modeSig.Set(mode)
	if mode == "" {
		p.searchOpenSig.Set(false)
	}
}

func (p *Panel) setEditing(id int64) {
	p.editSig.Set(id)
}

func (p *Panel) togglePin() {
	v := !p.pinSig.Peek()
	p.pinSig.Set(v)
	_ = p.send(proto.Msg{T: "pin_window", Q: "app.window_pinned",
		Value: map[bool]string{true: "true", false: "false"}[v]})
}

// SetPinned keeps the panel open when it loses focus, without telling the
// engine: the offscreen/demo modes use it so the preview stays visible.
func (p *Panel) SetPinned(v bool) { p.pinSig.Set(v) }

// Pinned reports the header pin state (app.window_pinned).
func (p *Panel) Pinned() bool { return p.pinSig.Peek() }

func (p *Panel) toggleReveal(id int64) {
	m := make(map[int64]bool, len(p.revealSig.Peek())+1)
	for k, v := range p.revealSig.Peek() {
		m[k] = v
	}
	m[id] = !m[id]
	p.revealSig.Set(m)
}

func itemKey(it proto.Item) string {
	if it.ID != 0 {
		return "id:" + strconv.FormatInt(it.ID, 10)
	}
	return "p:" + it.Type + ":" + it.Path
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(空)"
	}
	return s
}

func kindLabel(kind string) string {
	switch kind {
	case "text":
		return "文本"
	case "code":
		return "代码"
	case "url":
		return "链接"
	case "image", "gif":
		return "图片"
	case "file":
		return "文件"
	case "folder":
		return "文件夹"
	case "app":
		return "应用"
	case "rich_text":
		return "富文本"
	case "video":
		return "视频"
	}
	return kind
}

// ago renders a timestamp exactly like getConciseTime in shared/lib/utils.ts.
func ago(ms int64) string {
	if ms <= 0 {
		return ""
	}
	secs := int(time.Since(time.UnixMilli(ms)).Seconds())
	switch {
	case secs < 60:
		return "< 1分钟"
	case secs < 3600:
		return fmt.Sprintf("%d分钟前", secs/60)
	case secs < 86400:
		return fmt.Sprintf("%d小时前", secs/3600)
	default:
		return fmt.Sprintf("%d天前", secs/86400)
	}
}

// SetStorage shows the storage warning bar (engine pushes it).
func (p *Panel) SetStorage(total, limit, deletable int) {
	was := p.storageNear()
	p.storage = storageState{total: total, limit: limit, deletable: deletable}
	p.storageSig.Set(p.storage)
	if p.storageNear() && !was && !p.storageOff {
		p.toastSig.Set("剪贴板存储已用到上限的 90%，建议清理最旧的记录")
		time.AfterFunc(6*time.Second, func() {
			mygo.RunOnMain(func() {
				if p.toastSig.Peek() == "剪贴板存储已用到上限的 90%，建议清理最旧的记录" {
					p.toastSig.Set("")
				}
			})
		})
	}
}

func (p *Panel) storageNear() bool {
	st := p.storage
	return st.limit > 0 && st.total*10 >= st.limit*9
}

// storageBar is the banner between the header and the list (App.tsx
// storageBarStyle): accent-tinted background, message on the left, two small
// buttons on the right.
func (p *Panel) storageBar(pal palette, cleanup bool) {
	bg := blend(pal.accent, pal.card, 0.10)
	border := s.RGBA(pal.accent.R, pal.accent.G, pal.accent.B, 0.25)
	ui.Row().Style(s.Margin(6, 10), s.Padding(6, 10), s.Radius(6), s.Gap(8),
		s.Align(s.Center), s.BorderWidth(1), s.BorderColor(border), s.Background(bg)).Children(func() {
		text := fmt.Sprintf("存储已用 %d/%d（90%%），可清理最旧的 %d 条",
			p.storage.total, p.storage.limit, p.storage.deletable)
		if cleanup {
			text = fmt.Sprintf("清理模式：%d 条可删除（置顶和带标签的不在其中）", len(p.cleanupList.Peek()))
		}
		ui.Text(text).Style(s.FontSize(11), s.TextColor(pal.text), s.Grow(1), s.MaxLines(2))
		ui.Row().Style(s.Gap(6), s.NoShrink(true)).Children(func() {
			if cleanup {
				n := len(p.cleanupList.Peek())
				if n > 0 {
					p.smallButton(pal, "全部删除", p.deleteAllCleanup)
				} else {
					ui.Row().Style(s.Opacity(0.5)).Children(func() { p.smallButton(pal, "全部删除", func() {}) })
				}
				p.smallButton(pal, "退出清理", p.exitCleanup)
			} else {
				p.smallButton(pal, "清理旧记录", p.enterCleanup)
				p.smallButton(pal, "忽略", func() {
					p.storageOff = true
					p.showGen.Update(func(v int) int { return v + 1 })
				})
			}
		})
	})
}

func (p *Panel) enterCleanup() {
	p.cat = "clipboard"
	p.catSig.Set("clipboard")
	p.query = ""
	p.querySig.Set("")
	p.cleanupSig.Set(true)
	p.cleanupList.Set(nil)
	p.filter()
	_ = p.send(proto.Msg{T: "get_cleanup"})
}

func (p *Panel) exitCleanup() {
	p.cleanupSig.Set(false)
	p.cleanupList.Set(nil)
	p.filter()
}

func (p *Panel) deleteAllCleanup() {
	items := p.cleanupList.Peek()
	if len(items) == 0 {
		return
	}
	ids := make([]int64, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	_ = p.send(proto.Msg{T: proto.TDelete, IDs: ids})
	p.cleanupSig.Set(false)
	p.cleanupList.Set(nil)
	p.filter()
	p.toastSig.Set(fmt.Sprintf("已删除 %d 条旧记录", len(ids)))
	time.AfterFunc(3*time.Second, func() {
		mygo.RunOnMain(func() { p.toastSig.Set("") })
	})
}

// SetCleanup receives the cleanup candidate list from the engine.
func (p *Panel) SetCleanup(items []proto.Item) {
	p.cleanupList.Set(items)
	p.filter()
}

// Load sets entries without a window (demo/offscreen rendering).
func (p *Panel) Load(items []proto.Item, total int) {
	p.all = items
	p.total = total
	p.searchOpenSig.Set(false)
	p.filter()
}

// Update replaces the entries while the panel stays open.
func (p *Panel) Update(items []proto.Item, total int, compact bool, queue []int64, seq int) {
	if p.win == nil {
		return
	}
	if seq != 0 && seq != p.searchSeq {
		return
	}
	p.compact = compact
	p.queue = queue
	p.queueSig.Set(append([]int64(nil), queue...))
	if !p.shouldApplyListUpdate(seq) {
		return
	}
	p.all = items
	p.total = total
	p.filter()
}

func (p *Panel) shouldApplyListUpdate(seq int) bool {
	if seq != 0 {
		return seq == p.searchSeq
	}
	// 后台剪贴板刷新不能覆盖当前搜索、应用列表或文件搜索结果。
	return strings.TrimSpace(p.query) == "" && !isRemoteSearchCategory(p.cat)
}

// Append 翻页追加。
func (p *Panel) Append(items []proto.Item) {
	if p.win == nil {
		return
	}
	p.loadingMore = false
	if strings.TrimSpace(p.query) != "" || isRemoteSearchCategory(p.cat) {
		return
	}
	p.all = append(p.all, items...)
	p.filter()
}

// Toast 显示一条短提示（原版 useOverlays.pushToast），默认 3 秒；
// 需要用户操作的重启提示多留一会儿。
func (p *Panel) Toast(text string) {
	p.toastSig.Set(text)
	duration := 3 * time.Second
	if strings.Contains(text, "重启资源管理器") {
		duration = 8 * time.Second
	}
	time.AfterFunc(duration, func() {
		mygo.RunOnMain(func() {
			if p.toastSig.Peek() == text {
				p.toastSig.Set("")
			}
		})
	})
}

// Hide closes the panel. notify tells the engine, which keeps its own visible
// state for the hotkey toggle.
func (p *Panel) Hide(notify bool) {
	if p.win == nil {
		return
	}
	if p.visible {
		p.visible = false
		log.Println("panel: hide")
		p.win.Hide()
	}
	// The next show always receives a fresh snapshot. Keeping the previous
	// rows, decoded thumbnails and rich-text spans while hidden made the tray
	// process hold tens of MB after a single Win+V.
	p.all = nil
	p.shown = nil
	p.listSig.Set(nil)
	p.thumbs = map[any]*ui.Bitmap{}
	p.richCache = nil
	p.backdrop = nil
	p.tagItems = nil
	p.tagItemsSig.Set(nil)
	p.cleanupList.Set(nil)
	gen := p.lifeGen.Add(1)
	p.releaseMemorySoon()
	p.destroyIdleWindow(gen)
	if notify {
		_ = p.send(proto.Msg{T: proto.THidden})
	}
}

// releaseMemorySoon returns the large snapshot/bitmap allocations from the
// last popup to the OS. Go keeps freed heap pages until a GC and scavenge run;
// an idle tray app otherwise looks like it is still using all of them.
func (p *Panel) releaseMemorySoon() {
	time.AfterFunc(5*time.Second, func() {
		mygo.RunOnMain(func() {
			if p.visible {
				return
			}
			go func() {
				runtime.GC()
				debug.FreeOSMemory()
				trimWorkingSet()
			}()
		})
	})
}

// ReleaseMemorySoon runs the same idle reclaim after startup. Without it the
// process keeps the startup heap until the first popup is hidden or the Go
// runtime happens to collect again.
func (p *Panel) ReleaseMemorySoon() { p.releaseMemorySoon() }

// destroyIdleWindow releases the Direct3D/DirectWrite renderer and native
// window after the panel has stayed hidden. Rebuilding on the next Win+V takes
// a few milliseconds, while keeping it forever costs ~10 MB throughout idle.
func (p *Panel) destroyIdleWindow(gen uint64) {
	delay := 60 * time.Second
	if raw := os.Getenv("WINPASTE_UI_IDLE_WINDOW_MS"); raw != "" {
		ms, err := strconv.Atoi(raw)
		if err != nil || ms < 0 {
			return
		}
		delay = time.Duration(ms) * time.Millisecond
	}
	if delay == 0 {
		return
	}
	time.AfterFunc(delay, func() {
		mygo.RunOnMain(func() {
			if p.visible || p.lifeGen.Load() != gen || p.win == nil {
				return
			}
			log.Println("panel: destroy idle window")
			p.win.Destroy()
			p.win = nil
			p.listEl = nil
			go func() {
				runtime.GC()
				debug.FreeOSMemory()
				trimWorkingSet()
			}()
		})
	})
}

func (p *Panel) IsVisible() bool { return p.visible }

// OpenSettings switches the panel to the settings view and pulls the values.
func (p *Panel) OpenSettings() {
	p.setMode("settings")
	_ = p.send(proto.Msg{T: "get_settings"})
}

// ExpandSettingGroup opens one settings card by title. The offscreen demo
// uses it to reproduce the original panel's expanded screenshots.
func (p *Panel) ExpandSettingGroup(title string) {
	p.openGroups[title] = true
}

// SetSettings stores the snapshot pushed by the engine.
func (p *Panel) SetSettings(values map[string]string) {
	p.settings = values
	// 窗口图钉是持久化的（app.window_pinned）：启动时按它恢复。
	p.pinSig.Set(values["app.window_pinned"] == "true")
	for key, sig := range p.hotkeySigs {
		if raw, ok := values[key]; ok {
			if ks, err := ui.ParseKeyShortcut(raw); err == nil {
				sig.Set(ks)
			}
		}
	}
	p.settingsVer.Update(func(v int) int { return v + 1 })
}

// SetTheme applies a color-mode change immediately.
func (p *Panel) SetTheme(dark bool) {
	if p.dark == dark {
		return
	}
	p.dark = dark
	if dark {
		mygo.Theme.SetSource(mygo.ThemeDark)
	} else {
		mygo.Theme.SetSource(mygo.ThemeLight)
	}
	p.showGen.Update(func(v int) int { return v + 1 })
}
