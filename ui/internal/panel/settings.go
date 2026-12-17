package panel

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"strings"

	fluent "github.com/Yanguan619/ui-common/mygo/ui-common"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/proto"
)

// Option is one choice of a combo setting.
type Option struct {
	Value string
	Label string
}

// Setting is one row of the settings view. Kind picks the control:
// "switch", "number", "text", "combo", "hotkey", "slider", "volume", "kinds",
// "position", "path", "clear" or "button".
type Setting struct {
	Key     string
	Label   string
	Hint    string
	Kind    string
	Options []Option
	Min     float64
	Max     float64
	Step    float64
	// Confirm asks before the button acts, as clearing the history does.
	Confirm string
	// Button labels a "button" row; empty means the label itself.
	Button string
}

// Group is one collapsible card of the settings view.
type Group struct {
	Title    string
	Settings []Setting
}

// settingGroups mirrors SettingsPanel.tsx: five cards, in this order, all
// collapsed by default.
func (p *Panel) settingGroups() []Group {
	general := []Setting{
		{Key: "app.autostart", Label: "开机自启动", Kind: "switch"},
		{Key: "app.hide_tray_icon", Label: "隐藏托盘图标", Kind: "switch"},
		{Key: "app.edge_docking", Label: "贴边自动收纳", Kind: "switch",
			Hint: "窗口靠近屏幕边缘时自动缩进，鼠标悬停时滑出"},
		{Key: "position", Label: "面板呼出位置", Kind: "position"},
		{Key: "app.sound_enabled", Label: "按键音效", Kind: "switch"},
		{Key: "app.sticky_enabled", Label: "贴图功能", Kind: "switch",
			Hint: "开启后可将文字/图片贴到桌面"},
		{Key: "app.silent_start", Label: "静默启动", Kind: "switch",
			Hint: "启动后不显示主界面，仅可通过快捷键或托盘呼出"},
		{Key: "app.show_scroll_top_button", Label: "显示回到顶部按钮", Kind: "switch",
			Hint: "滚动一段距离后显示按钮，点击快速回到顶部。"},
		{Key: "app.tag_manager_enabled", Label: "标签管理页开关", Kind: "switch",
			Hint: "关闭后隐藏标签管理入口"},
		{Key: "restart_explorer", Label: "重启资源管理器", Kind: "button", Button: "重启",
			Hint:    "Win+V 接管时通常会自动重启资源管理器；若未生效可在这里手动重启（任务栏会短暂消失）",
			Confirm: "重启资源管理器？任务栏和桌面图标会短暂消失。"},
		{Key: "quit", Label: "退出 WinPaste", Kind: "button", Button: "退出",
			Hint:    "隐藏托盘图标后，这里也是退出的入口",
			Confirm: "确定要退出 WinPaste 吗？"},
	}
	if !p.devMode {
		general = insertAfterSetting(general, "app.autostart", []Setting{
			{Key: "app.autostart_admin", Label: "管理员权限开机自启动", Kind: "switch",
				Hint: "开启后每次开机自动以管理员身份静默启动（仅在开启时授权一次 UAC，之后开机不再弹窗）。开启会同时关闭普通开机自启，并需要以管理员身份重启应用。"},
		})
	}
	if !p.admin {
		general = insertAfterSetting(general, "app.tag_manager_enabled", []Setting{
			{Key: "restart_admin", Label: "以管理员身份重启", Kind: "button", Button: "重启",
				Hint: "以管理员权限重启后，才能在管理员窗口（如任务管理器、管理员终端）上使用截图和粘贴"},
		})
	}
	// 原版在按键音效开启时才渲染下面两行（GeneralSettingsGroup.tsx）。
	if p.settings["app.sound_enabled"] == "true" {
		general = insertAfterSetting(general, "app.sound_enabled", []Setting{
			{Key: "app.sound_volume", Label: "音量", Kind: "volume", Min: 0, Max: 100, Step: 1},
			{Key: "app.sound_paste_enabled", Label: "粘贴音效", Kind: "switch"},
		})
	}

	clipboard := []Setting{
		{Key: "app.persistent", Label: "持久化存储", Kind: "switch",
			Hint: "关闭后历史记录仅在当前运行期间保留"},
		{Key: "app.persistent_limit_enabled", Label: "限制条数", Kind: "switch",
			Hint: "关闭后存储记录无上限，请谨慎使用"},
		{Key: "app.persistent_limit", Label: "最大条数", Kind: "number", Min: 50, Max: 99999, Step: 50,
			Hint: "设置持久化存储的最大记录数（50-99999）。置顶和带标签的记录不会被删除"},
		{Key: "app.deduplicate", Label: "自动去重", Kind: "switch",
			Hint: "开启后，当复制已存在的内容时，会自动删除旧记录让新记录排在前面，防止列表出现重复项"},
		{Key: "app.capture_files", Label: "捕获文件", Kind: "switch"},
		{Key: "app.capture_rich_text", Label: "捕获富文本", Kind: "switch",
			Hint: "开启后可记录带格式的文本（如加粗、颜色等），单击粘贴纯文本，右键粘贴带格式"},
		{Key: "app.rich_text_snapshot_preview", Label: "富文本快照预览", Kind: "switch",
			Hint: "开启后将 HTML 富文本转为内存快照图用于条目和悬浮预览，显示更稳定但会增加内存占用"},
		{Key: "app.auto_hide_tags", Label: "自动隐藏标签", Kind: "switch",
			Hint: "开启后仅在点击「标签」按钮时显示标签，完成编辑后自动隐藏"},
		{Key: "app.pinned_collapsed", Label: "折叠置顶记录", Kind: "switch",
			Hint: "开启后，置顶的记录将折叠隐藏，不参与主列表的上下键选择"},
		{Key: "app.rich_paste_hotkey", Label: "带格式粘贴快捷键", Kind: "hotkey"},
		{Key: "app.delete_after_paste", Label: "粘贴后删除", Kind: "switch"},
		{Key: "app.move_to_top_after_paste", Label: "粘贴后置顶", Kind: "switch",
			Hint: "粘贴条目后自动移动到列表最前。"},
		{Key: "app.quick_paste_enabled", Label: "快捷粘贴", Kind: "switch",
			Hint: "开启后，按下快捷键可快速粘贴前9条记录，0 为第10条记录"},
		{Key: "app.sequential_mode", Label: "顺序粘贴模式", Kind: "switch",
			Hint: "开启后新复制的内容才会进入排队。正确流程：开启模式 → 连续复制多段内容（A、B、C）→ 去目标窗口连续按此快捷键，即可依次粘贴。"},
		{Key: "app.sequential_hotkey", Label: "顺序粘贴快捷键", Kind: "hotkey"},
		{Key: "app.paste_method", Label: "粘贴方案", Kind: "combo", Options: []Option{
			{"shift_insert", "Shift+Insert"}, {"ctrl_v", "Ctrl+V"}, {"game_mode", "游戏模式"},
		}},
		{Key: "app.privacy_protection", Label: "隐私保护", Kind: "switch",
			Hint: "自动模糊可能是密码、密钥或银行卡的敏感内容"},
		{Key: "app.privacy_protection_kinds", Label: "保护类型", Kind: "kinds"},
		{Key: "app.privacy_protection_custom_rules", Label: "自定义规则", Kind: "text",
			Hint: "每行一个正则表达式"},
		{Key: "app.hotkey", Label: "全局快捷键", Kind: "hotkey"},
		{Key: "app.screenshot_hotkey", Label: "截图快捷键", Kind: "hotkey",
			Hint: "按下后框选屏幕区域：Enter 复制，Esc 取消。清空则关闭截图。"},
		{Key: "app.record_hotkey", Label: "录屏快捷键", Kind: "hotkey",
			Hint: "框选区域后开始录制；停止时默认直接保存 MP4，也可在导出面板选择 GIF / WebP。清空则关闭录屏。"},
		{Key: "app.use_win_v_shortcut", Label: "接管 Win+V", Kind: "switch",
			Hint: "用 WinPaste 取代系统剪贴板历史；切换时会自动重启资源管理器使设置生效，系统面板不再弹出"},
	}

	appearance := []Setting{
		{Key: "app.color_mode", Label: "颜色模式", Kind: "combo", Options: []Option{
			{"light", "浅色"}, {"dark", "深色"}, {"system", "跟随系统"},
		}},
		{Key: "app.language", Label: "语言", Kind: "combo", Options: []Option{
			{"zh", "简体"}, {"tw", "繁體"}, {"en", "English"},
		}},
		{Key: "app.vibrancy_enabled", Label: "启用窗口透明", Kind: "switch"},
		{Key: "app.show_app_border", Label: "显示应用边框", Kind: "switch",
			Hint: "关闭后主窗口边框变为透明"},
		{Key: "app.show_source_app_icon", Label: "显示来源应用图标", Kind: "switch",
			Hint: "关闭后不显示来源应用图标，改为显示剪贴板条目类型图标"},
		{Key: "app.compact_mode", Label: "紧凑模式", Kind: "switch",
			Hint: "开启后剪贴板列表显示更密集，可容纳更多条目，鼠标悬停可预览"},
		{Key: "app.clipboard_item_font_size", Label: "条目字体大小", Kind: "slider",
			Min: 11, Max: 18, Step: 1, Hint: "调整剪贴板首页条目内容的字体大小"},
		{Key: "app.clipboard_tag_font_size", Label: "标签字体大小", Kind: "slider",
			Min: 8, Max: 14, Step: 1, Hint: "调整剪贴板条目标签的字体大小"},
	}

	data := []Setting{
		{Key: "app.data_path", Label: "数据存储路径", Kind: "path"},
		{Key: "clear_history", Label: "清空历史", Kind: "clear"},
	}

	shot := []Setting{
		{Key: "app.shot_quick_action", Label: "选区完成后的默认动作", Kind: "combo", Options: []Option{
			{"annotate", "进入标注"}, {"copy", "复制"}, {"pin", "贴图"}, {"save", "保存"}, {"ocr", "提取文字"},
		}, Hint: "按住 Alt 松开选区则总是进入标注"},
		{Key: "app.shot_auto_paste", Label: "复制后自动粘贴", Kind: "switch",
			Hint: "截图复制后自动向原窗口发送 Ctrl+V"},
		{Key: "app.shot_corner_radius", Label: "截图圆角", Kind: "slider", Min: 0, Max: 28, Step: 1},
		{Key: "app.shot_border", Label: "添加边框", Kind: "switch"},
		{Key: "app.shot_shadow", Label: "添加阴影", Kind: "switch"},
		{Key: "app.shot_cursor", Label: "截取鼠标指针", Kind: "switch",
			Hint: "截图时按 ` 可临时切换"},
		{Key: "app.shot_history_limit", Label: "截图历史条数", Kind: "number", Min: 0, Max: 500, Step: 10,
			Hint: "最多保留的截图数量，0 关闭历史"},
		{Key: "app.shot_selection_limit", Label: "选区历史条数", Kind: "number", Min: 0, Max: 500, Step: 10,
			Hint: "R / Shift+R 可回溯最近选区，0 关闭"},
		{Key: "app.ocr_lang", Label: "OCR 语言", Kind: "text",
			Hint: "留空自动选择；可填 zh-Hans、zh-Hant、en、ja、ko、fr、de、es、pt"},
		{Key: "app.ocr_hotkey", Label: "直接提取文字快捷键", Kind: "hotkey",
			Hint: "截图后直接进入本地 OCR"},
		{Key: "app.pin_clickthrough_hotkey", Label: "贴图鼠标穿透快捷键", Kind: "hotkey",
			Hint: "全局切换所有贴图的鼠标穿透；留空使用 Ctrl+Alt+P"},
		{Key: "app.shot_tool_order", Label: "标注工具顺序", Kind: "text",
			Hint: "逗号分隔：rect,ellipse,polyline,arrow,pen,highlighter,text,number,mosaic,eraser,automosaic,spotlight,watermark,magnifier；也可在截图工具栏 Alt+拖动"},
		{Key: "app.shot_hidden_tools", Label: "隐藏的标注工具", Kind: "text",
			Hint: "逗号分隔的工具名；截图工具栏 Alt+点击可切换"},
		{Key: "app.rec_audio", Label: "录制音频", Kind: "combo", Options: []Option{
			{"", "不录制"}, {"system", "系统声音"}, {"mic", "麦克风"},
			{"both", "系统声音 + 麦克风"},
		}, Hint: "MP4 音轨；GIF / WebP 无声"},
	}

	groups := []Group{
		{Title: "常规设置", Settings: general},
		{Title: "剪贴板设置", Settings: clipboard},
		{Title: "界面设置", Settings: appearance},
		{Title: "截图与 OCR", Settings: shot},
		{Title: "默认打开程序", Settings: []Setting{{Key: "default_apps", Label: "", Kind: "apps"}}},
		{Title: "数据管理", Settings: data},
	}
	kept := groups[:0]
	for _, g := range groups {
		if g.Title == "剪贴板设置" && !p.clipboard {
			continue
		}
		if g.Title == "截图与 OCR" && !p.screenCapture {
			continue
		}
		kept = append(kept, g)
	}
	return filterHiddenSettings(kept)
}

// settingsWithoutUI lists keys the engine still stores but the mygo panel has
// no control for yet (language packs, window border/vibrancy, per-item font
// sizes, edge docking and the scroll-to-top button). Showing a switch that
// changes nothing is worse than hiding the row until the feature exists.
var settingsWithoutUI = map[string]bool{
	"app.edge_docking":             true,
	"app.silent_start":             true,
	"app.show_scroll_top_button":   true,
	"app.language":                 true,
	"app.vibrancy_enabled":         true,
	"app.show_app_border":          true,
	"app.clipboard_item_font_size": true,
	"app.clipboard_tag_font_size":  true,
}

func filterHiddenSettings(groups []Group) []Group {
	out := make([]Group, 0, len(groups))
	for _, group := range groups {
		rows := make([]Setting, 0, len(group.Settings))
		for _, st := range group.Settings {
			if settingsWithoutUI[st.Key] {
				continue
			}
			rows = append(rows, st)
		}
		if len(rows) == 0 {
			continue
		}
		group.Settings = rows
		out = append(out, group)
	}
	return out
}

// insertAfterSetting splices rows after the one with key, preserving order.
func insertAfterSetting(rows []Setting, key string, extra []Setting) []Setting {
	for i := range rows {
		if rows[i].Key != key {
			continue
		}
		out := make([]Setting, 0, len(rows)+len(extra))
		out = append(out, rows[:i+1]...)
		out = append(out, extra...)
		return append(out, rows[i+1:]...)
	}
	return rows
}

func settingKey(st Setting) string { return st.Key }

func (p *Panel) value(st Setting) string { return p.settings[st.Key] }

func (p *Panel) boolValue(st Setting) bool { return p.settings[st.Key] == "true" }

// setValue writes the value through the engine and keeps the local copy in
// sync, so a later rebuild of the view shows what the user chose.
func (p *Panel) setValue(st Setting, v string) {
	if p.settings[st.Key] == v {
		return
	}
	p.settings[st.Key] = v
	_ = p.send(proto.Msg{T: "set", Key: st.Key, Value: v})
	if st.Key == "app.compact_mode" {
		p.compact = v == "true"
	}
	// 这些开关会改变设置页/面板本身的结构（多出滑杆行、隐藏标签入口、
	// 换卡片密度），改完立即重建；纯数值项不重建，拖动时不会被刷新打断。
	if rebuildSettingsView[st.Key] {
		p.settingsVer.Update(func(ver int) int { return ver + 1 })
	}
}

// rebuildSettingsView lists toggles whose new value changes what the panel or
// the settings page renders, not just how the engine behaves.
var rebuildSettingsView = map[string]bool{
	"app.sound_enabled":       true,
	"app.autostart_admin":     true,
	"app.tag_manager_enabled": true,
	"app.sticky_enabled":      true,
	"app.compact_mode":        true,
	"app.auto_hide_tags":      true,
	"app.pinned_collapsed":    true,
	"app.privacy_protection":  true,
}

func numberValue(raw string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || v != v {
		return 0
	}
	return v
}

func numberText(v float64) string {
	if v == math.Trunc(v) {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func (p *Panel) settingsView(pal palette) {
	if p.widthSig.Peek() >= 760 {
		p.settingsViewWide(pal)
		return
	}
	// .settings-view: 12px 上下；max-width 420 居中；scrollbar-gutter 两侧
	// 各预留约 15px，卡片再留 10px 外边距。352 宽下卡片正好 300 宽，
	// 更宽时随 .settings-view 一起放大到 370。
	inner := p.widthSig.Peek() - 2
	if inner > 420 {
		inner = 420
	}
	cardW := inner - 50
	if cardW < 300 {
		cardW = 300
	}
	pad := (inner - cardW) / 2
	if pad < 0 {
		pad = 0
	}
	ui.ScrollView().Style(s.Grow(1), s.Padding(12, float32(pad), 12, float32(pad)), s.Overflow(s.Scroll)).Children(func() {
		ui.Column().Style(s.Gap(12)).Children(func() {
			ui.DynamicOn(func() int { return p.settingsVer.Get() }, func(int) {
				for _, g := range p.settingGroups() {
					p.settingGroup(pal, g)
				}
				p.settingsFooter(pal)
			})
		})
	})
}

// settingsViewWide is the original two-level layout (SettingsPanel.tsx +
// settings.css @media min-width:760px): a 180px category nav on the left and
// the selected group in a pane on the right. The footer stays pinned below.
func (p *Panel) settingsViewWide(pal palette) {
	ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Align(s.Center)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.MaxWidth(840), s.Grow(1), s.MinHeight(0),
			s.Padding(12, 0, 4, 0)).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinHeight(0), s.Gap(12)).Children(func() {
				p.settingsNav(pal)
				p.settingsPaneView(pal)
			})
			ui.Row().Style(s.Width(s.Fill), s.Justify(s.Center),
				s.Padding(0, 12, 6, 12)).Children(func() { p.settingsFooter(pal) })
		})
	})
}

func (p *Panel) settingsNav(pal palette) {
	items := []struct {
		title string
		icon  *ui.SVG
	}{
		{"常规设置", slidersIcon},
		{"剪贴板设置", clipIcon},
		{"界面设置", paletteIcon},
		{"截图与 OCR", cameraIcon},
		{"默认打开程序", appWindowIcon},
		{"数据管理", databaseIcon},
	}
	nav := ui.Column().Style(s.Width(180), s.Height(s.Fill), s.NoShrink(true), s.Gap(2), s.Padding(6),
		s.Background(pal.card), s.BorderWidth(1), s.BorderColor(pal.cardBorder),
		s.Radius(8), s.Shadow(s.BoxShadow{Y: 2, Blur: 4, Color: s.RGBA(0, 0, 0, 0.04)}))
	nav.Children(func() {
		for _, item := range items {
			if item.title == "剪贴板设置" && !p.clipboard {
				continue
			}
			if item.title == "截图与 OCR" && !p.screenCapture {
				continue
			}
			title := item.title
			active := p.settingsPane == title
			row := ui.Row().Style(s.Padding(8, 10), s.Gap(8), s.Radius(4), s.Align(s.Center),
				s.BorderWidth(1), animateColors(), s.Dynamic(func() s.Attr {
					if p.settingsPane == title {
						return s.Of(s.Background(blend(pal.accent, pal.card, 0.12)),
							s.BorderColor(s.RGBA(pal.accent.R, pal.accent.G, pal.accent.B, 0.25)))
					}
					return s.Of(s.Background(s.Transparent), s.BorderColor(s.Transparent),
						s.Hover(s.Background(blend(s.RGBA(0, 0, 0, 1), pal.card, 0.02))))
				}))
			row.Children(func() {
				col := pal.muted
				if active {
					col = pal.accent
				}
				ui.Icon(item.icon).Style(s.FontSize(14), s.TextColor(col))
				ui.Text(title).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(col),
					s.SingleLine(true), s.Grow(1))
			})
			row.OnClick(func() {
				p.settingsPane = title
				p.settingsVer.Update(func(v int) int { return v + 1 })
			})
		}
	})
}

func (p *Panel) settingsPaneView(pal palette) {
	titles := []string{"常规设置"}
	if p.clipboard {
		titles = append(titles, "剪贴板设置")
	}
	titles = append(titles, "界面设置")
	if p.screenCapture {
		titles = append(titles, "截图与 OCR")
	}
	titles = append(titles, "默认打开程序", "数据管理")
	active := p.settingsPane
	found := false
	for _, title := range titles {
		if title == active {
			found = true
		}
	}
	if !found {
		active = titles[0]
	}
	pane := ui.Column().Style(s.Grow(1), s.Height(s.Fill), s.MinHeight(0), s.Background(pal.card),
		s.BorderWidth(1), s.BorderColor(pal.cardBorder), s.Radius(8),
		s.Shadow(s.BoxShadow{Y: 2, Blur: 4, Color: s.RGBA(0, 0, 0, 0.04)}),
		s.Overflow(s.ClipY))
	pane.Children(func() {
		ui.Text(active).Style(s.Padding(12, 16), s.FontSize(14), s.FontWeight(600),
			s.TextColor(pal.text))
		ui.Box().Style(s.Height(1), s.Background(pal.divider))
		ui.ScrollView().Style(s.Grow(1), s.Overflow(s.Scroll)).Children(func() {
			ui.Column().Style(s.Padding(8, 14, 12, 14)).Children(func() {
				for _, g := range p.settingGroups() {
					if g.Title != active {
						continue
					}
					p.groupRows(pal, g)
					break
				}
			})
		})
	})
}

func (p *Panel) settingGroup(pal palette, g Group) {
	open := ui.NewSignal(p.openGroups[g.Title])
	ui.Watch(open.Get, func(v, _ bool) { p.openGroups[g.Title] = v })
	hover := ui.NewSignal(false)

	card := ui.Column().Style(
		s.Radius(8), s.Background(pal.card),
		s.BorderWidth(1), s.BorderColor(pal.cardBorder),
		ui.Animate(&ui.Transition{Animation: ui.Snappy, Colors: true, Shadow: true}),
		s.Dynamic(func() s.Attr {
			if hover.Get() {
				if p.dark {
					return s.Of(s.BorderColor(blend(pal.accent, pal.card, 0.18)),
						s.Shadow(s.BoxShadow{Y: 18, Blur: 36, Color: s.RGBA(0, 0, 0, 0.3)}))
				}
				return s.Of(s.BorderColor(blend(pal.accent, pal.card, 0.18)),
					s.Shadow(s.BoxShadow{Y: 8, Blur: 16, Color: s.RGBA(0, 0, 0, 0.08)}))
			}
			if p.dark {
				return s.Shadow(s.BoxShadow{Y: 10, Blur: 22, Color: s.RGBA(0, 0, 0, 0.25)})
			}
			return s.Shadow(s.BoxShadow{Y: 4, Blur: 8, Color: s.RGBA(0, 0, 0, 0.06)})
		}),
	)
	card.OnHover(func(in bool) { hover.Set(in) })
	card.Children(func() {
		head := ui.Row().Style(s.Padding(14, 16), s.Align(s.Center), s.Gap(8),
			s.Dynamic(func() s.Attr {
				if open.Get() {
					return s.MinHeight(0)
				}
				// 原版折叠卡比展开卡的分组头高 2px（padding 内的行盒）。
				return s.MinHeight(47)
			}))
		head.Children(func() {
			// 原版 h3 的行高是 normal（约 17px），比 mygo 的默认行高矮 2px；
			// 不压下来的话分组内容整体下移。
			ui.Text(g.Title).Style(s.FontSize(14), s.FontWeight(600), s.TextColor(pal.text),
				s.FixedLineHeight(17), s.Grow(1))
			ui.Icon(chevronRightIcon).Style(s.FontSize(16), s.TextColor(pal.muted),
				animateReveal(),
				s.Dynamic(func() s.Attr {
					if open.Get() {
						return s.Rotate(90)
					}
					return s.Rotate(0)
				}))
		})
		head.OnClick(func() { open.Set(!open.Peek()) })

		ui.Show(open.Get, func() {
			// .group-content { padding: 10px 12px 12px }
			ui.Column().Style(s.Padding(10, 12, 12, 12),
				animateCollapse(),
				s.Enter(s.Collapse(true), s.Opacity(0)),
				s.Exit(s.Collapse(true), s.Opacity(0))).Children(func() {
				ui.Box().Style(s.Height(1), s.Background(pal.divider), s.Margin(0, 12, 6, 12))
				p.groupRows(pal, g)
			})
		})
	})
}

func (p *Panel) groupRows(pal palette, g Group) {
	settings := g.Settings
	// 原版：持久化关闭时剪贴板组只露「持久化存储」一行，其余项都藏在
	// props.persistent 的条件分支里。
	if g.Title == "剪贴板设置" && p.settings["app.persistent"] != "true" {
		settings = settings[:1]
	}
	for i, st := range settings {
		if st.Kind == "apps" {
			p.appsRows(pal)
			continue
		}
		mid := i < len(settings)-1
		// 管理员开机自启开启时，普通开机自启行在原版里是灰掉且不可点的。
		dim := st.Key == "app.autostart" && p.settings["app.autostart_admin"] == "true"
		p.settingRow(pal, st, mid, dim)
		if i < len(settings)-1 {
			ui.Box().Style(s.Height(1), s.Background(pal.divider), s.Margin(0, 8, 0, 8))
		}
	}
}

func (p *Panel) settingRow(pal palette, st Setting, mid, dim bool) {
	// The original .setting-item owns its 1px border inside min-height 44, so a
	// row followed by our separate divider needs one pixel less.
	minHeight := 44
	if mid {
		minHeight = 43
	}
	column := st.Kind == "combo" || st.Kind == "slider" || st.Kind == "position" || st.Kind == "kinds"
	if column {
		// 原版 slider 行是 50px（label 行盒 + 6 gap + 8 轨道 + 上下 6），
		// 比普通 44px 行高。
		if st.Kind == "slider" {
			minHeight = 50
			if mid {
				minHeight = 49
			}
		}
		gap := 14 // .setting-item.column gap 6 + the label's margin-bottom 8
		if st.Kind == "slider" {
			gap = 6
		}
		// 与普通设置行保持同样的左右内边距，否则标签和整行控件会向左凸出。
		box := ui.Column().Style(s.Padding(6, 8), s.Gap(gap), s.MinHeight(minHeight))
		if dim {
			box.Style(s.Opacity(0.5))
		}
		box.Children(func() {
			if st.Kind == "slider" {
				p.sliderControl(pal, st)
				return
			}
			p.settingLabel(pal, st)
			switch st.Kind {
			case "combo":
				p.comboControl(pal, st)
			case "position":
				p.positionControl(pal)
			case "kinds":
				p.kindsControl(pal, st)
			}
		})
		return
	}
	row := ui.Row().Style(s.Padding(10, 8), s.Gap(8), s.MinHeight(minHeight), s.Align(s.Center))
	if dim {
		row.Style(s.Opacity(0.5))
	}
	if st.Kind == "volume" {
		// GeneralSettingsGroup 给音量行的容差是 marginLeft: 18px。
		row.Style(s.Margin(0, 0, 0, 18))
	}
	row.Children(func() {
		ui.Column().Style(s.Grow(1), s.Gap(2)).Children(func() {
			p.settingLabel(pal, st)
			if st.Kind == "path" {
				if path := p.settings["app.data_path"]; path != "" {
					ui.Text(path).Style(s.FontSize(11), s.TextColor(pal.muted),
						s.SingleLine(true), s.MaxLines(1))
				}
			}
			if st.Kind == "volume" {
				ui.Textf("%d%%", int(math.Round(numberValue(p.value(st))))).
					Style(s.FontSize(11), s.TextColor(pal.muted))
			}
			if st.Kind == "number" && st.Key == "app.persistent_limit" && p.storage.total > 0 {
				ui.Textf("当前条数: %d", p.storage.total).
					Style(s.FontSize(11), s.TextColor(pal.faint), s.SingleLine(true))
			}
		})
		p.settingControl(pal, st, dim)
	})
}

func (p *Panel) settingLabel(pal palette, st Setting) {
	ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
		ui.Text(st.Label).Style(s.FontSize(14), s.FontWeight(500), s.TextColor(pal.text),
			s.SingleLine(true), s.Grow(1))
		if st.Hint != "" {
			help := ui.Icon(helpIcon).Style(s.FontSize(12), s.TextColor(s.RGBA(255, 152, 0, 1)))
			fluent.TipBottom(help, st.Hint)
		}
	})
}

func (p *Panel) settingControl(pal palette, st Setting, dim bool) {
	switch st.Kind {
	case "switch":
		p.switchControl(pal, st, dim)
	case "number":
		p.numberControl(st)
	case "text":
		p.textControl(st)
	case "volume":
		p.volumeControl(pal, st)
	case "hotkey":
		p.hotkeyControl(pal, st)
	case "button":
		p.buttonControl(pal, st)
	case "path":
		p.pathControl(pal)
	case "clear":
		p.clearControl(pal, st)
	}
}

// switchControl draws the original .switch through ui-common: a 40×20 track
// with a 12px knob at 3px inset, dark on a light track when off and white on
// the accent when on.
func (p *Panel) switchControl(pal palette, st Setting, disabled bool) {
	sig := ui.NewSignal(p.boolValue(st))
	ui.Watch(sig.Get, func(v, _ bool) {
		old := p.boolValue(st)
		if v == old {
			return
		}
		if st.Key == "app.autostart_admin" && !p.admin {
			// 引擎保存意图后会请求宿主提权重启；在引擎回推结果前
			// 先保持开关显示旧值，取消 UAC 时不需要额外回滚界面。
			sig.Set(old)
			p.askAdminAutostart(st, v)
			return
		}
		p.setValue(st, strconv.FormatBool(v))
	})
	fluent.SwitchControl(sig, fluent.SwitchOptions{
		Label: st.Label, Inert: disabled,
		Width: 40, Height: 20, Knob: 12, Inset: 2, Border: 1,
		Colors: fluent.SwitchColors{
			On: pal.accent, Off: pal.swTrack,
			KnobOn: s.RGBA(255, 255, 255, 1), KnobOff: pal.swKnob,
			BorderOn: pal.accent, BorderOff: pal.swBorder,
		},
	})
}

func (p *Panel) askAdminAutostart(st Setting, want bool) {
	msg := "开启此功能需要管理员权限。是否保存设置并立即以管理员身份重启 WinPaste？（重启后生效）"
	if !want {
		msg = "关闭此功能同样需要管理员权限。是否保存设置并立即以管理员身份重启 WinPaste？（重启后生效）"
	}
	p.confirm = &Setting{Confirm: msg}
	p.confirmDo = func() {
		p.setValue(st, strconv.FormatBool(want))
	}
	p.confirmSig.Set(true)
}

func (p *Panel) numberControl(st Setting) {
	sig := ui.NewSignal(numberValue(p.value(st)))
	ui.Watch(sig.Get, func(v, _ float64) {
		if v != numberValue(p.value(st)) {
			p.setValue(st, numberText(v))
		}
	})
	// NumberInput 自带 80px 输入框和加减按钮，不能再套一个更窄的固定宽度，
	// 否则文本框会被按钮挤到只剩一两位数字可见。
	ui.NumberInput(sig, st.Min, st.Max, st.Step).Style(s.FontSize(12))
}

func (p *Panel) textControl(st Setting) {
	sig := ui.NewSignal(p.value(st))
	ui.TextInput(sig).Placeholder("未设置").OnSubmit(func() { p.setValue(st, sig.Peek()) }).
		Style(s.Width(140), s.FontSize(11))
}

// comboControl is the original's row of equal, bordered choices: the chosen
// one filled with the accent, the rest white.
func (p *Panel) comboControl(pal palette, st Setting) {
	sig := ui.NewSignal(p.value(st))
	ui.Watch(sig.Get, func(v, _ string) {
		if v != p.value(st) {
			p.setValue(st, v)
		}
	})
	fluent.ChoiceRow(fluent.ChoiceRowOptions{
		Selected: sig, Options: p.choices(st.Options),
		Style: p.choiceStyle(pal),
	})
}

// positionControl is the three-way popup position: caret / mouse / center.
func (p *Panel) positionControl(pal palette) {
	cur := func() string {
		if p.settings["app.follow_caret"] == "true" {
			return "caret"
		}
		// 原版默认跟随鼠标（settingsStore.followMouse = true）。
		if p.settings["app.follow_mouse"] != "false" {
			return "mouse"
		}
		return "center"
	}
	options := []Option{{"caret", "随光标位置"}, {"mouse", "随鼠标位置"}, {"center", "屏幕居中"}}
	current := cur()
	selected := 0
	labels := make([]string, len(options))
	for i, option := range options {
		labels[i] = option.Label
		if option.Value == current {
			selected = i
		}
	}
	sig := ui.NewSignal(selected)
	track := blend(pal.text, pal.card, 0.025)
	thumb := pal.surface
	shadow := s.RGBA(0, 0, 0, 0.14)
	if p.dark {
		thumb = blend(pal.text, pal.card, 0.08)
		shadow = s.RGBA(0, 0, 0, 0.35)
	}
	border := blend(pal.text, pal.card, 0.12)
	fluent.SegmentedControl(fluent.SegmentedOptions{
		Key:      "winpaste-settings-position",
		Selected: sig,
		Labels:   labels,
		SlotW:    86,
		Height:   32,
		TrackH:   36,
		Inset:    2,
		Radius:   6,
		FontSize: 12,
		Style: fluent.SegmentedStyle{
			Track:  track,
			Thumb:  thumb,
			Border: border,
			Shadow: shadow,
			Text:   pal.text,
			Muted:  pal.muted,
		},
		OnPick: func(idx int) {
			v := options[idx].Value
			caret, mouse := "false", "false"
			switch v {
			case "caret":
				caret = "true"
			case "mouse":
				mouse = "true"
			}
			p.setValue(Setting{Key: "app.follow_caret"}, caret)
			p.setValue(Setting{Key: "app.follow_mouse"}, mouse)
		},
	})
}

func (p *Panel) choices(options []Option) []fluent.Choice {
	out := make([]fluent.Choice, 0, len(options))
	for _, o := range options {
		out = append(out, fluent.Choice{Value: o.Value, Label: o.Label})
	}
	return out
}

func (p *Panel) choiceStyle(pal palette) fluent.ChoiceStyle {
	onAccent := s.RGBA(255, 255, 255, 1)
	if p.dark {
		onAccent = s.RGBA(0, 0, 0, 1)
	}
	return fluent.ChoiceStyle{
		Height: 36, Radius: 4, Gap: 8, Border: 1, FontSize: 12,
		Fill: pal.card, BorderColor: pal.buttonBorder, Hover: pal.cardHover,
		SelectedFill: pal.accent, SelectedBorder: pal.accent,
		Text: pal.text, SelectedText: onAccent,
	}
}

// sliderControl is the font-size row: label and value on one line, the track
// beneath, as AppearanceSettingsGroup.tsx lays it out.
func (p *Panel) sliderControl(pal palette, st Setting) {
	sig := ui.NewSignal(float32(numberValue(p.value(st))))
	ui.Watch(sig.Get, func(v, _ float32) {
		if float64(v) != numberValue(p.value(st)) {
			p.setValue(st, numberText(float64(v)))
		}
	})
	ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Grow(1)).Children(func() { p.settingLabel(pal, st) })
		ui.DynamicOn(func() float32 { return sig.Get() }, func(v float32) {
			ui.Textf("%spx", numberText(float64(v))).
				Style(s.FontSize(10), s.TextColor(pal.muted), s.SingleLine(true))
		})
	})
	p.squareSlider(pal, sig, st.Min, st.Max, true)
}

// squareSlider is the original input[type=range]: an 8px square-corner
// track, accent fill, and a 16px square thumb overflowing above and below it.
func (p *Panel) squareSlider(pal palette, sig *ui.Signal[float32], lo, hi float64, fill bool) {
	look := fluent.SliderLook{Height: 8, TrackHeight: 8, Square: true, SolidThumb: true}
	colors := fluent.SliderColors{
		Track: blend(pal.accent, pal.card, 0.10),
		Fill:  pal.accent,
		Thumb: pal.accent,
	}
	width := float32(140)
	if fill {
		width = 0
	}
	fluent.Slider(sig, fluent.SliderOptions{
		Min: lo, Max: hi, Fill: fill, Width: width, Look: look, Colors: colors,
	}).Style(s.Y(-3))
}

// volumeControl is the sound-volume row: value and a 140px track beside it.
func (p *Panel) volumeControl(pal palette, st Setting) {
	sig := ui.NewSignal(float32(numberValue(p.value(st))))
	ui.Watch(sig.Get, func(v, _ float32) {
		if float64(v) != numberValue(p.value(st)) {
			p.setValue(st, numberText(float64(v)))
		}
	})
	p.squareSlider(pal, sig, st.Min, st.Max, false)
}

// kindsControl toggles the privacy masks: phone / idcard / email / secret /
// password, stored as a comma-separated list.
func (p *Panel) kindsControl(pal palette, st Setting) {
	kinds := []Option{{"phone", "手机号"}, {"idcard", "身份证"}, {"email", "邮箱"}, {"secret", "密钥"}, {"password", "密码"}}
	sig := ui.NewSignal(p.value(st))
	ui.Watch(sig.Get, func(v, _ string) {
		if v != p.value(st) {
			p.setValue(st, v)
		}
	})
	has := func(list, v string) bool {
		for _, part := range strings.Split(list, ",") {
			if strings.TrimSpace(part) == v {
				return true
			}
		}
		return false
	}
	ui.Row().Style(s.Gap(6), s.Wrap(true)).Children(func() {
		for _, k := range kinds {
			k := k
			chip := ui.Row().Style(s.Padding(4, 10), s.Radius(4), s.BorderWidth(1),
				s.Align(s.Center), animateColors(),
				s.Dynamic(func() s.Attr {
					if has(sig.Get(), k.Value) {
						return s.Of(s.Background(pal.accent), s.BorderColor(pal.accent))
					}
					return s.Of(s.Background(pal.card), s.BorderColor(pal.buttonBorder),
						s.Hover(s.Background(pal.cardHover)))
				}))
			chip.Children(func() {
				ui.Text(k.Label).Style(s.FontSize(11), animateColors(), s.Dynamic(func() s.Attr {
					if has(sig.Get(), k.Value) {
						if p.dark {
							return s.TextColor(s.RGBA(0, 0, 0, 1))
						}
						return s.TextColor(s.RGBA(255, 255, 255, 1))
					}
					return s.TextColor(pal.text)
				}))
			})
			chip.OnClick(func() {
				parts := strings.Split(sig.Peek(), ",")
				out := make([]string, 0, len(parts)+1)
				removed := false
				for _, part := range parts {
					part = strings.TrimSpace(part)
					if part == "" {
						continue
					}
					if part == k.Value {
						removed = true
						continue
					}
					out = append(out, part)
				}
				if !removed {
					out = append(out, k.Value)
				}
				sig.Set(strings.Join(out, ","))
			})
		}
	})
}

// hotkeySignal keeps one recorder signal per setting across view rebuilds,
// so a refresh does not discard a half-recorded shortcut.
func (p *Panel) hotkeySignal(st Setting) *ui.Signal[ui.KeyShortcut] {
	if p.hotkeySigs == nil {
		p.hotkeySigs = map[string]*ui.Signal[ui.KeyShortcut]{}
	}
	if sig, ok := p.hotkeySigs[st.Key]; ok {
		return sig
	}
	ks, err := ui.ParseKeyShortcut(p.value(st))
	if err != nil {
		ks = ui.KeyShortcut{}
	}
	sig := ui.NewSignal(ks)
	p.hotkeySigs[st.Key] = sig
	return sig
}

func (p *Panel) hotkeyControl(pal palette, st Setting) {
	sig := p.hotkeySignal(st)
	ui.Watch(sig.Get, func(ks, _ ui.KeyShortcut) {
		// 存储值的大小写/写法可能不同（Alt+C vs Alt+c），语义相同就不要回写，
		// 否则设置页会在“回写 -> 引擎回推”之间无限循环。
		if sameShortcut(p.value(st), ks) {
			return
		}
		acc := ks.Accelerator()
		if !strings.EqualFold(acc, p.value(st)) {
			p.setValue(st, acc)
		}
	})
	ui.ShortcutRecorder(sig).Style(s.Width(132), s.FontSize(11))
	_ = pal
}

func sameShortcut(raw string, ks ui.KeyShortcut) bool {
	cur, err := ui.ParseKeyShortcut(raw)
	return err == nil && cur == ks
}

func (p *Panel) buttonControl(pal palette, st Setting) {
	label := st.Button
	if label == "" {
		label = st.Label
	}
	btn := ui.Row().Style(s.Padding(4, 12), s.Radius(6), s.BorderWidth(1), s.Height(26),
		s.Background(pal.card), s.BorderColor(s.RGBA(128, 128, 128, 0.4)),
		s.Hover(s.Background(pal.cardHover)), s.Align(s.Center), s.Justify(s.Center), animateColors())
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(12), s.TextColor(pal.text), s.SingleLine(true))
	})
	btn.OnClick(func() {
		if st.Confirm != "" {
			p.confirm = &st
			p.confirmDo = nil
			p.confirmSig.Set(true)
			return
		}
		p.runSetting(st)
	})
}

func (p *Panel) runSetting(st Setting) {
	_ = p.send(proto.Msg{T: st.Key})
}

// pathControl is the data-folder row: the current path plus 更改 / 打开.
func (p *Panel) pathControl(pal palette) {
	ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
		p.smallButton(pal, "更改", func() { _ = p.send(proto.Msg{T: "choose_data_path"}) })
		p.smallButton(pal, "打开", func() { _ = p.send(proto.Msg{T: "open_data_folder"}) })
	})
}

func (p *Panel) clearControl(pal palette, st Setting) {
	red := s.RGBA(239, 68, 68, 1)
	btn := ui.Row().Style(s.Height(24), s.Padding(4, 12), s.Radius(4), s.BorderWidth(1),
		s.Background(pal.card), s.BorderColor(pal.buttonBorder), s.Align(s.Center), s.Gap(4),
		s.Hover(s.Background(pal.cardHover)), animateColors())
	btn.Children(func() {
		ui.Icon(trashIcon).Style(s.FontSize(12), s.TextColor(red))
		ui.Text("CLEAR").Style(s.FontSize(10), s.TextColor(red))
	})
	btn.OnClick(func() {
		p.confirm = &st
		p.confirm.Confirm = "确定清空全部未置顶的历史记录？"
		p.confirmDo = nil
		p.confirmSig.Set(true)
	})
}

func (p *Panel) smallButton(pal palette, label string, fn func()) {
	// .btn-icon + 行内 style：height 24、padding 4px 12px、font-size 10px。
	btn := ui.Row().Style(s.Height(24), s.Padding(4, 12), s.Radius(4), s.BorderWidth(1),
		s.Background(pal.card), s.BorderColor(pal.buttonBorder),
		s.Hover(s.Background(pal.cardHover)), s.Align(s.Center), s.Justify(s.Center), animateColors())
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(10), s.TextColor(pal.muted))
	})
	btn.OnClick(fn)
}

// appsRows is the default-apps group: five rows, each "未配置（点击选择）"
// until an app is chosen for the content type.
func (p *Panel) appsRows(pal palette) {
	for i, row := range appTypeLabels {
		row := row
		r := ui.Row().Style(s.Padding(10, 8), s.MinHeight(44), s.Gap(8), s.Align(s.Center),
			s.Cursor(s.CursorPointer), s.Hover(s.Background(pal.cardHover)), animateColors())
		r.Children(func() {
			ui.Text(row.label).Style(s.FontSize(14), s.FontWeight(500), s.TextColor(pal.text))
			path := p.settings["app."+row.key]
			label := "未配置（点击选择）"
			if path != "" {
				label = filepath.Base(path)
				label = strings.TrimSuffix(label, filepath.Ext(label))
			}
			ui.Text(label).Style(s.FontSize(12), s.TextColor(pal.muted), s.Grow(1),
				s.SingleLine(true))
			p.smallButton(pal, "更改", func() { p.openAppModal(row.key) })
		})
		r.OnClick(func() { p.openAppModal(row.key) })
		if i < len(appTypeLabels)-1 {
			ui.Box().Style(s.Height(1), s.Background(pal.divider), s.Margin(0, 8, 0, 8))
		}
	}
}

func (p *Panel) settingsFooter(pal palette) {
	// SettingsFooter.tsx: 操作区 margin-top 16；版本块与操作区之间 16；
	// 版本行、slogan 各 margin-bottom 4。
	ui.Column().Style(s.Align(s.Center), s.Margin(16, 0, 0, 0)).Children(func() {
		reset := ui.Row().Style(s.Padding(10, 16), s.Radius(8), s.Gap(8), s.Align(s.Center),
			s.Background(pal.card), s.BorderWidth(1), s.BorderColor(pal.cardBorder),
			s.Shadow(s.BoxShadow{Y: 4, Blur: 8, Color: s.RGBA(0, 0, 0, 0.06)}),
			s.Hover(s.Background(pal.cardHover)), animateColors())
		reset.Children(func() {
			ui.Icon(rotateIcon).Style(s.FontSize(16), s.TextColor(pal.text))
			ui.Text("恢复初始设置").Style(s.FontSize(13), s.FontWeight(500), s.TextColor(pal.text))
		})
		reset.OnClick(func() {
			st := Setting{Key: "reset_settings", Confirm: "确定恢复全部默认设置？"}
			p.confirm = &st
			p.confirmDo = nil
			p.confirmSig.Set(true)
		})

		ui.Column().Style(s.Align(s.Center), s.Margin(16, 0, 0, 0)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Justify(s.Center),
				s.Margin(0, 0, 4, 0)).Children(func() {
				version := p.settings["app.version"]
				label := "winpaste"
				if version != "" {
					label += " v" + version
				}
				ui.Text(label).Style(s.FontSize(13), s.FontWeight(500), s.TextColor(pal.muted))
				check := ui.Text(func() string {
					if s := p.updateStatus.Get(); s != "" {
						return s
					}
					return "检查更新"
				}).Style(s.FontSize(11), s.TextColor(func() s.Color {
					if strings.Contains(p.updateStatus.Get(), "失败") {
						return s.RGBA(255, 77, 79, 1)
					}
					return pal.accent
				}))
				check.OnClick(func() {
					p.checkUpdates()
				})
			})
			ui.Text("让复制与粘贴，保持有序").Style(s.FontSize(11), s.TextColor(pal.muted),
				s.Margin(0, 0, 4, 0))
			gh := ui.Row().Style(s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.Icon(githubIcon).Style(s.FontSize(12), s.TextColor(pal.accent))
				ui.Text("GitHub").Style(s.FontSize(11), s.FontWeight(500), s.TextColor(pal.accent))
			})
			gh.OnClick(func() {
				_ = p.send(proto.Msg{T: "open_url", Q: "https://github.com/eq1024/WinPaste"})
			})
		})
	})
}

func (p *Panel) confirmDialog() {
	if p.confirm == nil {
		return
	}
	st := *p.confirm
	ui.AlertDialog(p.confirmSig, "确认", st.Confirm,
		ui.AlertButton{Label: "取消", OnClick: func() {
			p.confirm = nil
			p.confirmDo = nil
		}},
		ui.AlertButton{Label: "确定", Destructive: true, OnClick: func() {
			action := p.confirmDo
			p.confirm = nil
			p.confirmDo = nil
			if action != nil {
				action()
			} else {
				p.runSetting(st)
			}
		}},
	)
}

var _ = fmt.Sprintf
