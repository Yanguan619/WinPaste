package main

import (
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/panel"
	"github.com/winpaste/ui/internal/proto"
	"github.com/winpaste/ui/internal/rec"
	"github.com/winpaste/ui/internal/shot"
)

func demoItems() []proto.Item {
	now := time.Now().UnixMilli()
	// WINPASTE_UI_DEMO_MATCH：只在像素对比时用，内容与 ui/baseline/stub.js 完全一致。
	if os.Getenv("WINPASTE_UI_DEMO_MATCH") != "" {
		return []proto.Item{
			{ID: 1, Type: "url", Preview: "https://github.com/egoist/mygo", App: "msedge.exe", Time: now - 60_000, Pinned: true},
			{ID: 2, Type: "code", Preview: "cargo check 2>&1 | Select-Object -Last 12", App: "WindowsTerminal.exe", Time: now - 300_000, Tags: []string{"dev", "常用"}},
			{ID: 3, Type: "text", Preview: "那你重启后 Win+V 应该立刻恢复。要我现在 mygo build 重新出包安装吗？", App: "opencode.exe", Time: now - 900_000},
		}
	}
	return []proto.Item{
		{ID: 1, Type: "url", Preview: "https://github.com/egoist/mygo", App: "msedge.exe", Time: now - 60_000, Pinned: true},
		{ID: 2, Type: "code", Preview: "cargo check 2>&1 | Select-Object -Last 12", App: "WindowsTerminal.exe", Time: now - 300_000, Tags: []string{"dev", "常用"}},
		{ID: 3, Type: "text", Preview: "那你重启后 Win+V 应该立刻恢复。要我现在 mygo build 重新出包安装吗？", App: "opencode.exe", Time: now - 900_000},
		{ID: 4, Type: "image", Preview: "截图 2026-12-08 101551.png", App: "ScreenSketch.exe", Time: now - 3600_000, HasThumb: true},
		{ID: 5, Type: "file", Path: `E:\Projects\WinPaste\crates\winpaste-app\src\app\window_manager.rs`, App: "explorer.exe", Time: now - 7200_000},
		{ID: 6, Type: "video", Path: `D:\Captures\demo.mp4`, App: "explorer.exe", Time: now - 8200_000},
		{ID: 7, Type: "text", Preview: "sk-live-9f3ab2cdef", App: "Code.exe", Time: now - 90_000_000, Tags: []string{"password"}, Chars: 51},
		{ID: 8, Type: "rich_text", Preview: "会议纪要：Q4 目标与分工", App: "WINWORD.EXE", Time: now - 100_000_000,
			Html: `<h3>会议纪要</h3><p><b>Q4 目标</b> 与 <span style="color:#0078d4">分工</span>，<i>下周三</i> 前完成。</p>`},
	}
}

// runDemo either renders the panel to a PNG (WINPASTE_UI_DEMO=1) or shows the
// real panel for a few seconds (WINPASTE_UI_DEMO=show), so the window can be
// checked against the foreground window.
func runDemo() {
	if out := os.Getenv("WINPASTE_SHOT_DEMO_PNG"); out != "" {
		if err := shot.RenderDemo(out); err != nil {
			log.Fatal(err)
		}
		log.Printf("wrote %s", out)
		return
	}
	items := demoItems()
	if os.Getenv("WINPASTE_UI_RICH") != "" {
		items = items[len(items)-1:] // 只看富文本那张卡片
	}
	if os.Getenv("WINPASTE_UI_DEMO") == "sticky" {
		runStickyDemo()
		return
	}
	if os.Getenv("WINPASTE_UI_DEMO") == "shot" {
		runShotDemo()
		return
	}
	if os.Getenv("WINPASTE_UI_DEMO") == "record" {
		runRecordDemo()
		return
	}
	if os.Getenv("WINPASTE_UI_DEMO") == "recdemo" {
		runRecordLiveDemo()
		return
	}
	if os.Getenv("WINPASTE_UI_DEMO") == "pin" {
		runPinDemo()
		return
	}
	if os.Getenv("WINPASTE_UI_DEMO") == "show" {
		showLive(items, true)
		return
	}
	if os.Getenv("WINPASTE_UI_DEMO") == "live" {
		showLive(items, false)
		return
	}

	p := panel.New(func(proto.Msg) error { return nil })
	p.SetDark(os.Getenv("WINPASTE_UI_DARK") != "")
	p.Load(items, 42)
	if os.Getenv("WINPASTE_UI_DEMO_MATCH") != "" {
		// stub.js 只返回了部分设置，其余走原版 settingsStore 的默认值；
		// 这里补齐同样的结果，截图对比时开关状态才一致。
		matched := map[string]string{
			"app.color_mode":                 "light",
			"app.language":                   "zh",
			"app.compact_mode":               "false",
			"app.show_app_border":            "true",
			"app.show_source_app_icon":       "true",
			"app.clipboard_item_font_size":   "13",
			"app.clipboard_tag_font_size":    "10",
			"app.privacy_protection":         "true",
			"app.privacy_protection_kinds":   "phone,idcard,email,secret",
			"app.auto_hide_tags":             "false",
			"app.rich_text_snapshot_preview": "false",
			"app.pinned_collapsed":           "false",
			"app.window_pinned":              "false",
			"app.theme":                      "fluent",
			"app.vibrancy_enabled":           "true",
			"app.language_selected":          "true",
			"app.silent_start":               "true",
			"app.show_scroll_top_button":     "true",
			"app.tag_manager_enabled":        "true",
			"app.persistent":                 "false",
			"app.persistent_limit_enabled":   "false",
			"app.persistent_limit":           "1000",
			"app.deduplicate":                "true",
			"app.capture_files":              "false",
			"app.capture_rich_text":          "false",
			"app.delete_after_paste":         "false",
			"app.move_to_top_after_paste":    "true",
			"app.sequential_mode":            "false",
			"app.sequential_hotkey":          "Alt+V",
			"app.quick_paste_enabled":        "true",
			"app.rich_paste_hotkey":          "Ctrl+Shift+Z",
			"app.hotkey":                     "Alt+C",
			"app.use_win_v_shortcut":         "false",
			"app.paste_method":               "shift_insert",
			"app.sound_enabled":              "false",
			"app.sound_volume":               "50",
			"app.sound_paste_enabled":        "true",
			"app.sticky_enabled":             "false",
			"app.show_search_box":            "true",
			"app.arrow_key_selection":        "true",
		}
		if os.Getenv("WINPASTE_UI_SOUND_ON") != "" {
			matched["app.sound_enabled"] = "true"
		}
		p.SetSettings(matched)
	}
	if os.Getenv("WINPASTE_UI_SETTINGS") != "" {
		p.OpenSettings()
		for _, title := range strings.Split(os.Getenv("WINPASTE_UI_SETTINGS_OPEN"), ",") {
			if title = strings.TrimSpace(title); title != "" {
				p.ExpandSettingGroup(title)
			}
		}
	}
	if os.Getenv("WINPASTE_UI_TAGS") != "" {
		p.SetTags(map[string]int{"dev": 12, "常用": 5}, map[string]string{"dev": "#3b82f6"})
		p.OpenTags()
		if os.Getenv("WINPASTE_UI_TAG_ITEMS") != "" {
			p.SetTagItems(items)
			if os.Getenv("WINPASTE_UI_TAG_GRID") != "" {
				p.SetTagGrid(true)
			}
		}
		if kind := os.Getenv("WINPASTE_UI_MODAL"); kind != "" {
			p.OpenTagDialog(kind, "dev")
		}
	}

	out := "panel.png"
	if len(os.Args) > 1 {
		out = os.Args[len(os.Args)-1]
	}
	scale := float32(2)
	if os.Getenv("WINPASTE_UI_DUMP_1X") != "" {
		scale = 1
	}
	height := 380
	if raw := os.Getenv("WINPASTE_UI_DEMO_H"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			height = v
		}
	}
	demoWidth := 352
	if raw := os.Getenv("WINPASTE_UI_DEMO_W"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			demoWidth = v
		}
	}
	p.SetWidth(demoWidth)
	img := ui.Render(p.View, demoWidth, height, scale)
	f, err := os.Create(out)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		log.Fatal(err)
	}
	log.Printf("wrote %s", out)
}

// runShotDemo opens the real screenshot overlay without the Rust engine, for
// checking capture, selection, copy and pin by hand.
func runShotDemo() {
	mygo.App.SetName("WinPaste")
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(func() {
		shots := shot.New(func(proto.Msg) error { return nil })
		r := rec.New(func(proto.Msg) error { return nil })
		shots.SetRecorder(r)
		shots.Capture()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// runRecordDemo opens the overlay with Enter wired to start recording.
func runRecordDemo() {
	mygo.App.SetName("WinPaste")
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(func() {
		shots := shot.New(func(proto.Msg) error { return nil })
		r := rec.New(func(proto.Msg) error { return nil })
		shots.SetRecorder(r)
		shots.Record()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// runRecordLiveDemo shows the control bar over a fixed region without the
// engine. It is a visual check only: the engine owns capture and saving, so
// no file is written in this mode.
func runRecordLiveDemo() {
	mygo.App.SetName("WinPaste")
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(func() {
		r := rec.New(func(proto.Msg) error { return nil })
		rect := image.Rect(200, 200, 840, 680)
		if raw := os.Getenv("WINPASTE_REC_RECT"); raw != "" {
			parts := strings.Split(raw, ",")
			if len(parts) == 4 {
				x, _ := strconv.Atoi(parts[0])
				y, _ := strconv.Atoi(parts[1])
				w, _ := strconv.Atoi(parts[2])
				h, _ := strconv.Atoi(parts[3])
				if w > 0 && h > 0 {
					rect = image.Rect(x, y, x+w, y+h)
				}
			}
		}
		r.Start(rect, 300, 300)
		secs := 20
		if raw := os.Getenv("WINPASTE_REC_SECONDS"); raw != "" {
			if v, err := strconv.Atoi(raw); err == nil && v > 0 {
				secs = v
			}
		}
		time.AfterFunc(time.Duration(secs)*time.Second, func() {
			mygo.RunOnMain(func() { r.Stop(false) })
		})
		time.AfterFunc(time.Duration(secs+20)*time.Second, func() {
			mygo.RunOnMain(func() { mygo.App.Quit() })
		})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// runPinDemo opens one pinned image without the Rust engine, so the pin's
// hover bar, drag, copy and close can be checked without a full-screen overlay.
func runPinDemo() {
	mygo.App.SetName("WinPaste")
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(func() {
		img := image.NewRGBA(image.Rect(0, 0, 320, 200))
		for y := 0; y < 200; y++ {
			for x := 0; x < 320; x++ {
				img.SetRGBA(x, y, color.RGBA{uint8(x * 255 / 320), uint8(y * 255 / 200), 180, 255})
			}
		}
		shots := shot.New(func(proto.Msg) error { return nil })
		shots.PinImage(img, image.Rect(400, 300, 720, 500))
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// showLive pops the panel for 4 seconds, then quits. Used to measure whether
// the panel takes the foreground window away from the app underneath.
func showLive(items []proto.Item, autoQuit bool) {
	p := panel.New(func(proto.Msg) error { return nil })
	mygo.App.SetName("WinPasteDemo")
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(func() {
		p.Build()
		p.Load(items, 42)
		if os.Getenv("WINPASTE_UI_SETTINGS") != "" {
			p.OpenSettings()
		}
		if os.Getenv("WINPASTE_UI_TAGS") != "" {
			p.SetTags(map[string]int{"dev": 12, "常用": 5}, map[string]string{"dev": "#3b82f6"})
			p.OpenTags()
		}
		// 开发预览没有引擎接管焦点：钉住面板，失焦时不要自动隐藏。
		if !autoQuit {
			p.SetPinned(true)
		}
		p.Show(items, 42, os.Getenv("WINPASTE_UI_DARK") != "", false, false, nil)
		log.Print("shown")
		if autoQuit {
			time.AfterFunc(4*time.Second, func() {
				mygo.RunOnMain(func() { p.Hide(false) })
				mygo.App.Quit()
			})
		}
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// runStickyDemo 开两张便签，确认窗口能建起来、不崩。
func runStickyDemo() {
	s := panel.NewStickies(func(m proto.Msg) error { log.Printf("sticky -> %s", m.T); return nil })
	mygo.App.OnWindowAllClosed(func() {})
	mygo.App.WhenReady(func() {
		s.Open(proto.Sticky{ID: 1, Content: "第一张便签\n第二行内容", Kind: "text", X: 200, Y: 200, W: 260, H: 200, Top: true})
		s.Open(proto.Sticky{ID: 2, Content: "第二张便签", Kind: "text", X: 500, Y: 260, W: 240, H: 180})
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}
