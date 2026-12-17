package panel

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
)

// 设置视图：开关要真的向引擎发 set，不能只翻个颜色。
func TestSettingsSwitchSendsSet(t *testing.T) {
	var sent []proto.Msg
	p := New(func(m proto.Msg) error { sent = append(sent, m); return nil })
	p.SetSettings(map[string]string{"app.autostart": "true"})
	p.OpenSettings()
	p.ExpandSettingGroup("常规设置")

	test := ui.NewTester(p.View, width, height)
	test.ClickAt(ui.Point{X: 298, Y: 165}) // 常规组的第一个开关

	for _, m := range sent {
		if m.T == "set" && m.Key == "app.autostart" {
			if m.Value != "false" {
				t.Fatalf("autostart toggled to %q, want false", m.Value)
			}
			return
		}
	}
	t.Fatalf("no set message for app.autostart; got %+v", sent)
}

func TestPositionChoiceUpdatesFollowSettings(t *testing.T) {
	var sent map[string]string
	p := New(func(m proto.Msg) error {
		if m.T == "set" {
			if sent == nil {
				sent = map[string]string{}
			}
			sent[m.Key] = m.Value
		}
		return nil
	})
	p.SetSettings(map[string]string{"app.follow_caret": "false", "app.follow_mouse": "true"})
	p.OpenSettings()
	p.ExpandSettingGroup("常规设置")

	test := ui.NewTester(p.View, width, height)
	test.Frame()
	if err := test.Click("随光标位置"); err != nil {
		t.Fatal(err)
	}
	if sent["app.follow_caret"] != "true" || sent["app.follow_mouse"] != "false" {
		t.Fatalf("caret choice sent %+v, want caret=true and mouse=false", sent)
	}

	sent = nil
	test.Frame()
	if err := test.Click("屏幕居中"); err != nil {
		t.Fatal(err)
	}
	if sent["app.follow_caret"] != "false" || p.settings["app.follow_mouse"] != "false" {
		t.Fatalf("center choice sent %+v, settings %+v, want caret=false and mouse=false", sent, p.settings)
	}
}

func TestAdminAutostartConfirmsBeforeElevation(t *testing.T) {
	var sent []proto.Msg
	p := New(func(m proto.Msg) error { sent = append(sent, m); return nil })
	p.SetAdmin(false)
	p.SetSettings(map[string]string{"app.autostart_admin": "false"})
	p.OpenSettings()
	p.ExpandSettingGroup("常规设置")

	test := ui.NewTester(p.View, width, height)
	test.Frame()
	label, ok := test.Find("管理员权限开机自启动")
	if !ok {
		t.Fatalf("missing admin autostart row: %v", test.Texts())
	}
	test.ClickAt(ui.Point{X: 298, Y: label.Center().Y})
	test.Frame()
	for _, m := range sent {
		if m.T == "set" && m.Key == "app.autostart_admin" {
			t.Fatalf("changed admin autostart before confirmation: %+v", m)
		}
	}
	if !test.HasText("开启此功能需要管理员权限") {
		t.Fatalf("missing elevation confirmation: %v", test.Texts())
	}
	if err := test.Click("取消"); err != nil {
		t.Fatal(err)
	}
	test.Frame()
	for _, m := range sent {
		if m.T == "set" && m.Key == "app.autostart_admin" {
			t.Fatalf("cancelled confirmation still changed admin autostart: %+v", m)
		}
	}
	test.ClickAt(ui.Point{X: 298, Y: label.Center().Y})
	test.Frame()
	if err := test.Click("确定"); err != nil {
		t.Fatal(err)
	}
	for _, m := range sent {
		if m.T == "set" && m.Key == "app.autostart_admin" {
			if m.Value != "true" {
				t.Fatalf("admin autostart set to %q, want true", m.Value)
			}
			return
		}
	}
	t.Fatalf("confirmed admin autostart did not send set; got %+v", sent)
}

func TestAdminAutostartAppliesDirectlyWhenElevated(t *testing.T) {
	var sent []proto.Msg
	p := New(func(m proto.Msg) error { sent = append(sent, m); return nil })
	p.SetAdmin(true)
	p.SetSettings(map[string]string{"app.autostart_admin": "false"})
	p.OpenSettings()
	p.ExpandSettingGroup("常规设置")

	test := ui.NewTester(p.View, width, height)
	test.Frame()
	label, ok := test.Find("管理员权限开机自启动")
	if !ok {
		t.Fatalf("missing admin autostart row: %v", test.Texts())
	}
	test.ClickAt(ui.Point{X: 298, Y: label.Center().Y})
	test.Frame()
	if test.HasText("开启此功能需要管理员权限") {
		t.Fatal("elevated process should not ask for elevation")
	}
	for _, m := range sent {
		if m.T == "set" && m.Key == "app.autostart_admin" && m.Value == "true" {
			return
		}
	}
	t.Fatalf("elevated admin autostart toggle did not send set; got %+v", sent)
}

// 设置分组折叠/展开要有过渡动画，不能瞬间开关。
func TestSettingGroupCollapseAnimates(t *testing.T) {
	p := New(func(proto.Msg) error { return nil })
	p.SetSettings(map[string]string{})
	p.OpenSettings()
	p.ExpandSettingGroup("常规设置")

	test := ui.NewTester(p.View, width, height)
	test.Frame()
	if !test.HasText("开机自启动") {
		t.Fatalf("展开的常规组缺少设置项：%v", test.Texts())
	}
	head, ok := test.Find("常规设置")
	if !ok {
		t.Fatal("找不到常规设置分组头")
	}
	nextBefore, ok := test.Find("剪贴板设置")
	if !ok {
		t.Fatal("找不到下一个设置分组")
	}
	test.ClickAt(head.Center())
	if !test.Animating() {
		t.Fatal("折叠分组没有启动过渡动画")
	}
	test.Advance(40 * time.Millisecond)
	test.Frame()
	nextMid, ok := test.Find("剪贴板设置")
	if !ok {
		t.Fatal("折叠中途找不到下一个设置分组")
	}
	test.Advance(300 * time.Millisecond)
	test.Frame()
	if test.HasText("开机自启动") {
		t.Fatal("折叠结束后设置项仍然存在")
	}
	nextAfter, ok := test.Find("剪贴板设置")
	if !ok {
		t.Fatal("折叠结束后找不到下一个设置分组")
	}
	if !(nextAfter.Y < nextMid.Y && nextMid.Y < nextBefore.Y) {
		t.Fatalf("折叠没有逐帧推动下方卡片：%v -> %v -> %v", nextBefore.Y, nextMid.Y, nextAfter.Y)
	}
	test.ClickAt(head.Center())
	if !test.Animating() {
		t.Fatal("展开分组没有启动过渡动画")
	}
	test.Advance(300 * time.Millisecond)
	test.Frame()
	if !test.HasText("开机自启动") {
		t.Fatal("展开结束后设置项没有回来")
	}
}

func TestDeleteConfirmDontAskSkipsLaterDialogs(t *testing.T) {
	var sent []proto.Msg
	p := New(func(m proto.Msg) error {
		sent = append(sent, m)
		return nil
	})
	p.SetSettings(map[string]string{})
	p.OpenTagDialog("item-delete", "")

	test := ui.NewTester(p.View, width, height)
	test.Frame()
	test.Advance(400 * time.Millisecond)
	test.Frame()
	if !test.HasText("不再提醒") {
		t.Fatalf("删除确认弹窗缺少“不再提醒”：%v", test.Texts())
	}

	p.deleteDontAsk.Set(true)
	p.deleteItemAfterConfirm(1, p.deleteDontAsk.Peek())
	var saved, deleted bool
	for _, m := range sent {
		if m.T == "set" && m.Key == deleteConfirmSetting && m.Value == "false" {
			saved = true
		}
		if m.T == proto.TDelete && m.ID == 1 {
			deleted = true
		}
	}
	if !saved || !deleted {
		t.Fatalf("勾选不再提醒后没有保存设置或删除条目：%+v", sent)
	}

	sent = nil
	p.confirmDeleteItem(2)
	if p.itemDeleteOpen.Peek() {
		t.Fatal("选择不再提醒后再次删除仍弹出了确认框")
	}
	for _, m := range sent {
		if m.T == proto.TDelete && m.ID == 2 {
			return
		}
	}
	t.Fatalf("跳过确认后没有直接删除条目：%+v", sent)
}

func TestPanelPlacement(t *testing.T) {
	p := New(func(proto.Msg) error { return nil })
	p.SetSettings(map[string]string{
		"app.follow_mouse": "false",
		"app.follow_caret": "false",
	})
	if got := p.popupAnchor(); got != popupAtCenter {
		t.Fatalf("popupAnchor() = %v, want center", got)
	}

	d := mygo.Display{
		Bounds:   mygo.Rectangle{X: 1920, Y: 0, Width: 2560, Height: 1440},
		WorkArea: mygo.Rectangle{X: 1920, Y: 0, Width: 2560, Height: 1400},
	}
	got := panelPlacement(p.popupAnchor(), mygo.Point{X: 2000, Y: 100}, d, 352, 420)
	want := mygo.Point{X: 3024, Y: 510}
	if got != want {
		t.Fatalf("centered panel at %+v, want %+v", got, want)
	}

	d = mygo.Display{
		Bounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		WorkArea: mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 720},
	}
	got = panelPlacement(popupAtCenter, mygo.Point{}, d, 352, 420)
	want = mygo.Point{X: 784, Y: 300}
	if got != want {
		t.Fatalf("centered panel at %+v, want %+v", got, want)
	}

	p = New(func(proto.Msg) error { return nil })
	if got := p.popupAnchor(); got != popupAtMouse {
		t.Fatalf("popupAnchor() = %v, want mouse", got)
	}

	d = mygo.Display{
		Bounds:   mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1080},
		WorkArea: mygo.Rectangle{X: 0, Y: 0, Width: 1920, Height: 1040},
	}
	got = panelPlacement(p.popupAnchor(), mygo.Point{X: 1900, Y: 1000}, d, 352, 420)
	want = mygo.Point{X: 1536, Y: 568}
	if got != want {
		t.Fatalf("pointer panel at %+v, want %+v", got, want)
	}
}

func TestSameShortcutIgnoresCasing(t *testing.T) {
	ks, err := ui.ParseKeyShortcut("Alt+c")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !sameShortcut("Alt+C", ks) {
		t.Fatal("Alt+C and Alt+c should be the same shortcut")
	}
	if sameShortcut("Alt+V", ks) {
		t.Fatal("Alt+V and Alt+c should differ")
	}
}

// 面板：回车要把选中条目的 id 发给引擎。
func TestEnterPastesSelection(t *testing.T) {
	var sent []proto.Msg
	p := New(func(m proto.Msg) error { sent = append(sent, m); return nil })
	p.Load([]proto.Item{
		{ID: 11, Type: "text", Preview: "first"},
		{ID: 22, Type: "text", Preview: "second"},
	}, 2)

	test := ui.NewTester(p.View, width, height)
	test.Key(0, ui.KeyDown)
	test.Key(0, ui.KeyEnter)

	for _, m := range sent {
		if m.T == proto.TPaste {
			if m.ID != 22 {
				t.Fatalf("pasted id %d, want 22", m.ID)
			}
			return
		}
	}
	t.Fatalf("no paste message; got %+v", sent)
}

func TestSearchRequestsAreSequenced(t *testing.T) {
	var sent []proto.Msg
	p := New(func(m proto.Msg) error { sent = append(sent, m); return nil })
	p.query = "first"
	p.cat = "clipboard"
	p.scheduleSearch(0)
	p.query = "second"
	p.cat = "files"
	p.scheduleSearch(0)

	if len(sent) != 2 {
		t.Fatalf("sent %d search requests, want 2", len(sent))
	}
	if sent[0].Seq == 0 || sent[1].Seq <= sent[0].Seq {
		t.Fatalf("search sequence did not advance: %+v", sent)
	}
	if sent[1].Mode != "files" || sent[1].Q != "second" {
		t.Fatalf("latest search request = %+v", sent[1])
	}
}

func TestStaleSearchAndBackgroundRefreshCannotReplaceResults(t *testing.T) {
	p := New(func(proto.Msg) error { return nil })
	p.query = "needle"
	p.searchSeq = 7

	if p.shouldApplyListUpdate(6) {
		t.Fatal("stale search response was accepted")
	}
	if !p.shouldApplyListUpdate(7) {
		t.Fatal("current search response was rejected")
	}
	if p.shouldApplyListUpdate(0) {
		t.Fatal("background clipboard refresh replaced active search")
	}

	p.query = ""
	p.cat = "apps"
	if p.shouldApplyListUpdate(0) {
		t.Fatal("background clipboard refresh replaced installed app list")
	}
	p.cat = "clipboard"
	if !p.shouldApplyListUpdate(0) {
		t.Fatal("background refresh was rejected on the clipboard list")
	}
}

func TestPasteAppLaunchesExecutable(t *testing.T) {
	var sent []proto.Msg
	p := New(func(m proto.Msg) error { sent = append(sent, m); return nil })
	p.pasteItem(proto.Item{Type: "app", Path: `C:\Windows\System32\notepad.exe`}, "plain")

	for _, m := range sent {
		if m.T == "launch_app" && m.Q == `C:\Windows\System32\notepad.exe` {
			return
		}
	}
	t.Fatalf("app item did not send launch_app: %+v", sent)
}

func TestOpenRemoteResultsUsesPath(t *testing.T) {
	var sent []proto.Msg
	p := New(func(m proto.Msg) error { sent = append(sent, m); return nil })
	p.openItem(proto.Item{Type: "app", Path: `C:\Windows\System32\notepad.exe`})
	p.openItem(proto.Item{Type: "file", Path: `C:\Temp\report.pdf`})

	if len(sent) != 2 {
		t.Fatalf("sent %d messages, want 2: %+v", len(sent), sent)
	}
	if sent[0].T != "launch_app" || sent[0].Q != `C:\Windows\System32\notepad.exe` {
		t.Fatalf("app result sent %+v", sent[0])
	}
	if sent[1].T != proto.TOpen || sent[1].ID != 0 || sent[1].Q != `C:\Temp\report.pdf` {
		t.Fatalf("file result sent %+v", sent[1])
	}
}
