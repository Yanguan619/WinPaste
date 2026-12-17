package panel

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	fluent "github.com/Yanguan619/ui-common/mygo/ui-common"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/winpaste/ui/internal/httpget"
	"github.com/winpaste/ui/internal/proto"
)

// updateInfo mirrors UpdateModalData in the original settings footer.
type updateInfo struct {
	Version string
	Notes   string
	URL     string
}

var appTypeLabels = []struct{ key, label string }{
	{"text", "文本"}, {"image", "图片"}, {"video", "视频"}, {"code", "代码"}, {"url", "URL"},
}

func appExt(kind string) string {
	switch kind {
	case "image":
		return ".png"
	case "text", "code":
		return ".txt"
	case "url", "link", "html":
		return ".html"
	case "rtf":
		return ".rtf"
	case "file":
		return ".txt"
	}
	return ""
}

var recommendKeywords = map[string][]string{
	"image": {"photo", "paint", "image", "adobe", "picture", "snip", "viewer", "画图", "照片", "看图"},
	"text":  {"text", "note", "code", "edit", "write", "office", "word", "记事本", "文档"},
	"code":  {"text", "note", "code", "edit", "write", "office", "word", "记事本", "文档"},
	"url":   {"browser", "chrome", "edge", "firefox", "web", "internet"},
}

func (p *Panel) openAppModal(kind string) {
	p.appModalSig.Set(kind)
	p.appQuerySig.Set("")
	p.appDropSig.Set(false)
	p.appsSig.Set(nil)
	p.relatedSig.Set(nil)
	p.appsLoadedSig.Set(false)
	_ = p.send(proto.Msg{T: proto.TGetApps, Q: appExt(kind)})
}

// SetApps receives installed apps and the file-association recommendations.
func (p *Panel) SetApps(apps, related []proto.AppInfo) {
	p.appsSig.Set(apps)
	p.relatedSig.Set(related)
	p.appsLoadedSig.Set(true)
}

func (p *Panel) recommendedApps(kind string) []proto.AppInfo {
	related := p.relatedSig.Peek()
	apps := p.appsSig.Peek()
	seen := map[string]bool{}
	out := make([]proto.AppInfo, 0, len(related))
	for _, a := range related {
		if !seen[a.Path] {
			seen[a.Path] = true
			out = append(out, a)
		}
	}
	for _, kw := range recommendKeywords[kind] {
		for _, a := range apps {
			if seen[a.Path] || !strings.Contains(strings.ToLower(a.Name), kw) {
				continue
			}
			seen[a.Path] = true
			out = append(out, a)
		}
	}
	return out
}

func (p *Panel) otherApps(kind string) []proto.AppInfo {
	rec := p.recommendedApps(kind)
	seen := map[string]bool{}
	for _, a := range rec {
		seen[a.Path] = true
	}
	blockImage := []string{"music", "player", "sound", "video", "audio", "code", "terminal", "powershell", "cmd"}
	blockMedia := []string{"photo", "image", "paint", "text", "note", "code", "word", "excel"}
	out := make([]proto.AppInfo, 0, len(p.appsSig.Peek()))
	for _, a := range p.appsSig.Peek() {
		if seen[a.Path] {
			continue
		}
		lower := strings.ToLower(a.Name)
		if kind == "image" && containsAny(lower, blockImage) {
			continue
		}
		if (kind == "video" || kind == "audio") && containsAny(lower, blockMedia) {
			continue
		}
		out = append(out, a)
	}
	return out
}

func containsAny(s string, words []string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func (p *Panel) saveDefaultApp(kind, path string) {
	if kind == "" || path == "" {
		return
	}
	p.settings["app."+kind] = path
	_ = p.send(proto.Msg{T: "set", Key: "app." + kind, Value: path})
	p.appModalSig.Set("")
	p.settingsVer.Update(func(v int) int { return v + 1 })
}

// appSelectorModal ports AppSelectorModal.tsx: a 500px card with a select-like
// control (recommended group + all apps), browse and cancel buttons.
func (p *Panel) appSelectorModal(pal palette) {
	kind := p.appModalSig.Peek()
	if kind == "" {
		return
	}
	w := float32(width) - 48
	if w > 500 {
		w = 500
	}
	if w < 240 {
		w = 240
	}
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(v, _ bool) {
		if !v && p.appModalSig.Peek() != "" {
			p.appModalSig.Set("")
		}
	})
	fluent.DialogWith(open, fluent.DialogStyle{
		Overlay: s.RGBA(0, 0, 0, 0.4), Fill: pal.card, Border: pal.cardBorder,
		Shadow: s.RGBA(0, 0, 0, 0.18), ShadowY: 8, ShadowBlur: 24,
		Radius: 8, Padding: 24, Width: w,
	}, func(ui.Element) {
		ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
			ui.Text("选择应用").Style(s.FontSize(20), s.FontWeight(600), s.TextColor(pal.text))
			selector := ui.Column().Style(s.Padding(4), s.Radius(4), s.BorderWidth(1),
				s.BorderColor(pal.border),
				s.Background(blend(s.RGBA(0, 0, 0, 1), pal.card, 0.03)))
			selector.Children(func() {
				ctrl := ui.Row().Style(s.Height(38), s.Padding(0, 8), s.Gap(8), s.Radius(4),
					s.BorderWidth(1), s.BorderColor(pal.inputBorder), s.Background(pal.inputBg),
					s.Align(s.Center))
				ctrl.Children(func() {
					ui.Text(func() string {
						if !p.appsLoadedSig.Get() {
							return "正在搜索应用..."
						}
						return "搜索应用..."
					}).Style(s.FontSize(12), s.TextColor(pal.faint), s.Grow(1))
					ui.Icon(chevronRightIcon).Style(s.FontSize(14), s.TextColor(pal.muted),
						animateReveal(),
						s.Dynamic(func() s.Attr {
							if p.appDropSig.Get() {
								return s.Rotate(270)
							}
							return s.Rotate(90)
						}))
				})
				ctrl.OnClick(func() { p.appDropSig.Set(!p.appDropSig.Get()) })

				ui.Show(func() bool { return p.appDropSig.Get() }, func() {
					ui.Column().Style(s.Width(s.Fill),
						animateReveal(), s.Enter(s.Opacity(0), s.Y(-4)), s.Exit(s.Opacity(0), s.Y(-4))).Children(func() {
						ui.DynamicOn(func() string {
							return fmt.Sprintf("%d|%d|%s", len(p.appsSig.Get()), len(p.relatedSig.Get()),
								strings.ToLower(p.appQuerySig.Get()))
						}, func(string) {
							p.appOptionList(pal, kind)
						})
					})
				})
			})
			ui.Row().Style(s.Gap(12)).Children(func() {
				p.dialogButton(pal, "浏览文件", true, p.browseApp)
				p.dialogButton(pal, "取消", false, func() { p.appModalSig.Set("") })
			})
		})
	})
}

func (p *Panel) appOptionList(pal palette, kind string) {
	q := strings.ToLower(strings.TrimSpace(p.appQuerySig.Peek()))
	match := func(a proto.AppInfo) bool {
		return q == "" || strings.Contains(strings.ToLower(a.Name), q) ||
			strings.Contains(strings.ToLower(a.Path), q)
	}
	rec := make([]proto.AppInfo, 0)
	for _, a := range p.recommendedApps(kind) {
		if match(a) {
			rec = append(rec, a)
		}
	}
	others := make([]proto.AppInfo, 0)
	for _, a := range p.otherApps(kind) {
		if match(a) {
			others = append(others, a)
		}
	}
	list := ui.Column().Style(s.MaxHeight(240), s.Overflow(s.Scroll))
	list.Children(func() {
		group := func(title string, apps []proto.AppInfo) {
			if len(apps) == 0 {
				return
			}
			ui.Text(title).Style(s.Padding(8, 8, 4, 8), s.FontSize(11), s.FontWeight(600),
				s.TextColor(pal.faint))
			for _, a := range apps {
				a := a
				row := ui.Row().Style(s.Padding(6, 8), s.Gap(8), s.Radius(4), s.Align(s.Center),
					s.Hover(s.Background(pal.cardHover)), animateColors())
				row.Children(func() {
					ui.Text(a.Name).Style(s.FontSize(12), s.FontWeight(500), s.TextColor(pal.text),
						s.SingleLine(true))
					ui.Text(a.Path).Style(s.FontSize(10), s.TextColor(pal.faint), s.SingleLine(true),
						s.Grow(1))
				})
				row.OnClick(func() { p.saveDefaultApp(kind, a.Path) })
			}
		}
		group("系统推荐", rec)
		group("所有应用", others)
	})
}

func (p *Panel) dialogButton(pal palette, label string, primary bool, fn func()) {
	fluent.DialogButton(fluent.DialogButtonOptions{
		Label: label, Primary: primary, Grow: true, Height: 36, FontSize: 13,
		Colors: fluent.DialogButtonColors{
			Fill: pal.card, Border: pal.buttonBorder, Hover: pal.cardHover, Text: pal.text,
			PrimaryFill: pal.accent, PrimaryBorder: pal.accent,
			PrimaryHover: blend(s.RGBA(0, 0, 0, 1), pal.accent, 0.9),
			PrimaryText:  s.RGBA(255, 255, 255, 1),
		},
		OnClick: fn,
	})
}

func (p *Panel) browseApp() {
	kind := p.appModalSig.Peek()
	if kind == "" {
		return
	}
	p.blurHold = true
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: p.win,
			Title:  "选择应用程序",
			Filters: []mygo.FileFilter{{Name: "Applications",
				Extensions: []string{"exe", "cmd", "bat", "lnk"}}},
		})
		mygo.RunOnMain(func() {
			p.blurHold = false
			if p.win != nil {
				p.win.Focus()
			}
			if err == nil && len(paths) > 0 {
				p.saveDefaultApp(kind, paths[0])
			}
		})
	}()
}

// UpdateStatus is the footer's “检查更新” label.
func (p *Panel) UpdateStatus() string { return p.updateStatus.Get() }

func (p *Panel) setUpdateStatus(text string, clearAfter time.Duration) {
	p.updateStatus.Set(text)
	if clearAfter > 0 {
		time.AfterFunc(clearAfter, func() {
			mygo.RunOnMain(func() {
				if p.updateStatus.Peek() == text {
					p.updateStatus.Set("")
				}
			})
		})
	}
}

type githubRelease struct {
	TagName string `json:"tag_name"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

func (p *Panel) checkUpdates() {
	if p.updateStatus.Get() != "" {
		return
	}
	p.setUpdateStatus("检查中...", 0)
	version := p.settings["app.version"]
	go func() {
		info, status, err := fetchLatestRelease(version)
		mygo.RunOnMain(func() {
			p.updateStatus.Set("")
			if err != nil {
				if status == "已打开浏览器" {
					_ = p.send(proto.Msg{T: "open_url",
						Q: "https://github.com/eq1024/WinPaste/releases/latest"})
					return
				}
				p.setUpdateStatus("检查失败", 3*time.Second)
				return
			}
			if info == nil {
				p.setUpdateStatus(status, 3*time.Second)
				return
			}
			p.updateInfo = info
			p.updateSig.Update(func(v int) int { return v + 1 })
		})
	}()
}

func fetchLatestRelease(currentVersion string) (*updateInfo, string, error) {
	body, statusCode, err := httpget.Get(
		"https://api.github.com/repos/eq1024/WinPaste/releases/latest",
		8*time.Second,
		4<<20,
	)
	if err != nil {
		return nil, "", err
	}
	if statusCode == 403 || statusCode == 429 {
		return nil, "已打开浏览器", fmt.Errorf("rate limited")
	}
	if statusCode != 200 {
		return nil, "", fmt.Errorf("github: HTTP %d", statusCode)
	}
	var rel githubRelease
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, "", err
	}
	remote := strings.TrimPrefix(strings.TrimSpace(rel.TagName), "v")
	current := strings.TrimPrefix(strings.TrimSpace(currentVersion), "v")
	if !versionNewer(remote, current) {
		return nil, "已是最新版本", nil
	}
	url := rel.HTMLURL
	for _, a := range rel.Assets {
		if strings.HasSuffix(strings.ToLower(a.Name), ".exe") {
			url = a.URL
			break
		}
	}
	return &updateInfo{Version: remote, Notes: rel.Body, URL: url}, "", nil
}

func versionNewer(remote, current string) bool {
	a, b := strings.Split(remote, "."), strings.Split(current, ".")
	for i := 0; i < len(a) || i < len(b); i++ {
		x, y := 0, 0
		if i < len(a) {
			x, _ = strconv.Atoi(a[i])
		}
		if i < len(b) {
			y, _ = strconv.Atoi(b[i])
		}
		if x > y {
			return true
		}
		if x < y {
			return false
		}
	}
	return false
}

func (p *Panel) updateModal(pal palette) {
	info := p.updateInfo
	if info == nil {
		return
	}
	w := float32(width) - 48
	if w > 320 {
		w = 320
	}
	open := ui.NewSignal(true)
	ui.Watch(open.Get, func(v, _ bool) {
		if !v && p.updateInfo != nil {
			p.updateInfo = nil
			p.updateSig.Update(func(v int) int { return v + 1 })
		}
	})
	fluent.DialogWith(open, fluent.DialogStyle{
		Overlay: s.RGBA(0, 0, 0, 0.4), Fill: pal.card, Border: pal.cardBorder,
		Shadow: s.RGBA(0, 0, 0, 0.18), ShadowY: 8, ShadowBlur: 24,
		Radius: 8, Padding: 24, Width: w,
	}, func(ui.Element) {
		ui.Column().Style(s.Width(s.Fill), s.Gap(16)).Children(func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
				ui.Text("🚀 发现新版本").Style(s.FontSize(20), s.FontWeight(600), s.TextColor(pal.text))
				badge := ui.Row().Style(s.Padding(2, 6), s.Radius(4), s.Background(pal.accent))
				badge.Children(func() {
					ui.Text("v"+info.Version).Style(s.FontSize(12), s.TextColor(s.RGBA(255, 255, 255, 1)))
				})
			})
			notes := info.Notes
			if strings.TrimSpace(notes) == "" {
				notes = "暂无更新说明"
			}
			ui.ScrollView().Style(s.MaxHeight(200), s.Padding(12), s.Radius(8),
				s.BorderWidth(1), s.BorderColor(pal.cardBorder),
				s.Background(blend(s.RGBA(0, 0, 0, 1), pal.card, 0.03)), s.Overflow(s.Scroll)).
				Children(func() {
					ui.Text(notes).Style(s.FontSize(13), s.TextColor(pal.text))
				})
			ui.Row().Style(s.Gap(12)).Children(func() {
				p.dialogButton(pal, "取消", false, func() {
					p.updateInfo = nil
					p.updateSig.Update(func(v int) int { return v + 1 })
				})
				p.dialogButton(pal, "立即更新", true, p.downloadUpdate)
			})
		})
	})
}

func (p *Panel) downloadUpdate() {
	info := p.updateInfo
	if info == nil || info.URL == "" {
		return
	}
	url := info.URL
	p.updateInfo = nil
	p.updateSig.Update(func(v int) int { return v + 1 })
	// 没有 .exe 资产时 GitHub 的下载地址是 release 页面，交给浏览器打开。
	if !strings.HasSuffix(strings.ToLower(url), ".exe") {
		_ = p.send(proto.Msg{T: "open_url", Q: url})
		return
	}
	p.setUpdateStatus("下载中...", 0)
	go func() {
		err := downloadInstaller(url)
		mygo.RunOnMain(func() {
			if err != nil {
				p.setUpdateStatus("下载失败", 3*time.Second)
				return
			}
			p.setUpdateStatus("", 0)
		})
	}()
}

func downloadInstaller(url string) error {
	path := filepath.Join(os.TempDir(), "winpaste_Update_Installer.exe")
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	status, requestErr := httpget.Download(url, f, 2*time.Minute)
	closeErr := f.Close()
	if requestErr != nil {
		_ = os.Remove(path)
		return requestErr
	}
	if status != 200 {
		_ = os.Remove(path)
		return fmt.Errorf("download: HTTP %d", status)
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return closeErr
	}
	cmd := exec.Command(path)
	return cmd.Start()
}
