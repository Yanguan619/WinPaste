// Command winpaste-ui is the clipboard panel: mygo native UI driven by the Rust
// engine over a loopback socket. Launched without --addr it is the app host
// (tray, single instance, in-process engine DLL); launched with --addr it is
// only a panel client.
//
//	go build -o bin/winpaste-ui.exe ./cmd/winpaste-ui
//	winpaste-ui.exe --pipe winpaste-ui-1234
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/egoist/mygo"
	clicmd "github.com/winpaste/ui/internal/cli"
	"github.com/winpaste/ui/internal/ipc"
	"github.com/winpaste/ui/internal/panel"
	"github.com/winpaste/ui/internal/proto"
	"github.com/winpaste/ui/internal/rec"
	"github.com/winpaste/ui/internal/shot"
)

func main() {
	if os.Getenv("WINPASTE_UI_DEMO") == "" {
		if handled, code := clicmd.Main(os.Args[1:]); handled {
			os.Exit(code)
		}
	}
	if os.Getenv("MYGO_GPU") == "" {
		_ = os.Setenv("MYGO_GPU", "0")
	}
	_ = flag.Bool("minimized", false, "start without showing the panel")
	addr := flag.String("addr", "", "engine address, host:port")
	quitForUpgrade := flag.String("quit-for-upgrade", "", "quit the WinPaste instance with this PID")
	flag.Parse()

	// Log goes to stderr; development launch tools capture it in their console.
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	fmt.Fprintf(os.Stderr, "main: addr=%q\n", *addr)
	devMode := mygo.IsDev()
	appName := "WinPaste"
	if devMode {
		// A separate name keeps the dev instance out of the installed app's
		// single-instance lock, so both can run side by side.
		appName = "WinPaste Dev"
	}
	mygo.App.SetName(appName)

	hostMode := *addr == ""
	if hostMode && !mygo.App.RequestSingleInstanceLock() {
		return
	}
	if *quitForUpgrade != "" {
		return
	}

	engineAddr := *addr
	addrFile := ""
	if engineAddr == "" {
		engineAddr = os.Getenv("WINPASTE_UI_ADDR")
	}
	// `mygo dev` launches without --addr. Attach to a running engine, or start
	// the Rust engine ourselves so the panel has real data in development too.
	if engineAddr == "" && os.Getenv("WINPASTE_UI_DEMO") == "" {
		if ensureEngine() != "" {
			addrFile = engineAddrFile()
		}
	}
	// Never fall back to sample rows on our own: a panel that looks real but
	// is not connected to the engine hides every bug. WINPASTE_UI_DEMO=1 is
	// still there for pure UI work.
	if engineAddr == "" && addrFile == "" && os.Getenv("WINPASTE_UI_DEMO") == "" {
		log.Fatal("host: no engine DLL found; run scripts/build-engine.ps1, set " +
			"WINPASTE_ENGINE_DLL, or set WINPASTE_UI_DEMO=1 for sample data")
	}
	if v := os.Getenv("WINPASTE_UI_DEMO"); v != "" {
		runDemo()
		return
	}
	if hostMode && isElevated() && os.Getenv("WINPASTE_DISABLE_CAPTURE_BROKER") == "" {
		go func() {
			if err := clicmd.ServeCaptureBroker(); err != nil && !errors.Is(err, clicmd.ErrCaptureBrokerAlreadyRunning) {
				log.Printf("host: capture broker unavailable: %v", err)
			}
		}()
	}

	var client *ipc.Client
	if addrFile != "" {
		client = ipc.NewFromFile(addrFile)
	} else {
		client = ipc.New(engineAddr)
	}
	if hostMode {
		mygo.App.OnSecondInstance(func(args []string, _ string) {
			if upgradeQuitTargets(args, os.Getpid()) {
				mygo.RunOnMain(quitApp)
				return
			}
			_ = client.Send(proto.Msg{T: "hosted_show"})
		})
		mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
			_ = client.Send(proto.Msg{T: "quit"})
			stopEngine()
		})
	}
	p := panel.New(client.Send)
	p.SetCapabilities(capsClipboard, capsScreenCapture)
	p.SetAdmin(isElevated())
	p.SetDevMode(mygo.IsDev())
	pinToast = func(text string) { p.Toast(text) }
	stickies := panel.NewStickies(client.Send)
	hostStickies = stickies
	shots := shot.New(client.Send)
	recorder := rec.New(client.Send)
	shots.SetRecorder(recorder)
	var settingsCache map[string]string

	mygo.App.OnWindowAllClosed(func() {}) // a hidden panel is not a reason to quit
	mygo.App.WhenReady(func() {
		if hostMode {
			tray := setupHostTray(client.Send, shots)
			hostTray = tray
			shots.SetMenuRefresh(func() {
				if tray != nil {
					tray.SetMenu(hostMenu(client.Send, shots))
				}
			})
			registerPinShortcuts(shots)
		}
		// Headless recording check: drive a fixed rectangle through the real
		// engine without the overlay or any input injection.
		if spec := os.Getenv("WINPASTE_REC_SELFTEST"); spec != "" {
			go runRecSelfTest(spec, recorder)
		}

		go client.Run(func(m proto.Msg) {
			log.Printf("ipc: <- %s", m.T)
			switch m.T {
			case "caps":
				capsClipboard = m.Clipboard
				capsScreenCapture = m.ScreenCapture && buildScreenCapture
				mygo.RunOnMain(func() {
					p.SetCapabilities(capsClipboard, capsScreenCapture)
					if hostMode && hostTray != nil {
						hostTray.SetMenu(hostMenu(client.Send, shots))
					}
				})
			case proto.TShow:
				mygo.RunOnMain(func() {
					p.EnsureWindow()
					p.ApplySize(m.W, m.H)
					p.Show(m.Items, m.Total, m.Dark, m.Compact, m.AppSearch, m.Queue)
				})
			case proto.TUpdate:
				mygo.RunOnMain(func() {
					if m.Append {
						p.Append(m.Items)
					} else {
						p.Update(m.Items, m.Total, m.Compact, m.Queue, m.Seq)
					}
					// 缩略图是 update 才带上的，检查用：在主线程再出一张图。
					if out := os.Getenv("WINPASTE_UI_DUMP"); out != "" {
						p.Dump(out)
					}
				})
			case proto.THide:
				mygo.RunOnMain(func() { p.Hide(false) })
			case proto.TPasted:
				mygo.RunOnMain(func() {
					// 图钉开着时面板保持可见：引擎那边的 WINDOW_PINNED
					// 同样按"不隐藏"处理。
					if !p.Pinned() {
						p.Hide(false)
					}
				})
			case proto.TStorage:
				// 存储用量先到，随后的 show 渲染时带上，不需要额外重绘。
				mygo.RunOnMain(func() { p.SetStorage(m.Total, m.X, m.Y) })
			case "settings", "settings_changed":
				// "settings" 是完整快照（首次读取 / 重置）；"settings_changed"
				// 是某次 set 之后引擎回推的合并用快照。两者都要立刻喂给截图、
				// 录屏、托盘这些运行时消费方，否则设置要等下次启动才生效。
				full := m.T == "settings"
				values := m.Settings
				mygo.RunOnMain(func() {
					settingsCache = mergeSettings(settingsCache, values)
					shots.Configure(settingsCache)
					recorder.Configure(settingsCache)
					registerClickThroughShortcut(shots, settingsCache)
					applyTrayVisibility(settingsCache)
					if full {
						p.SetSettings(settingsCache)
					}
					if len(settingsCache) == 0 {
						// 原版：设置读取失败时弹一条 toast（useToastListener）。
						p.Toast("设置读取失败")
					}
					if out := os.Getenv("WINPASTE_UI_DUMP"); out != "" {
						p.Dump(out)
					}
				})
			case "restart_host":
				if hostMode {
					admin := m.Mode == "admin"
					mygo.RunOnMain(func() {
						if err := restartApp(admin); err != nil {
							log.Printf("host: restart failed: %v", err)
							p.Toast("已取消管理员权限重启")
							if admin {
								// 引擎会据此撤销刚才为提权重启保存的
								// 管理员自启意图；普通重启按钮没有待撤销项。
								_ = client.Send(proto.Msg{T: "admin_restart_cancelled"})
							}
						}
					})
				}
			case "toast":
				text := m.Text
				mygo.RunOnMain(func() { p.Toast(text) })
			case "theme":
				mygo.RunOnMain(func() { p.SetTheme(m.Dark) })
			case "settings_view":
				mygo.RunOnMain(func() { p.OpenSettings() })
			case "tags":
				mygo.RunOnMain(func() { p.SetTags(m.TagsInfo, m.TagColors) })
			case "tag_items":
				items := m.Items
				mygo.RunOnMain(func() { p.SetTagItems(items) })
			case proto.TApps:
				apps, related := m.Apps, m.Related
				mygo.RunOnMain(func() { p.SetApps(apps, related) })
			case proto.TCleanupItems:
				items := m.Items
				mygo.RunOnMain(func() { p.SetCleanup(items) })
			case proto.TSound:
				kind := m.Q
				// 读设置要走主线程；PlaySound 自己再起 goroutine 合成音频。
				mygo.RunOnMain(func() { p.PlaySound(kind) })
			case proto.TCapture:
				mode := m.Mode
				mygo.RunOnMain(func() { shots.CaptureMode(mode) })
			case proto.TRecord:
				mygo.RunOnMain(func() {
					if recorder.Recording() {
						recorder.Stop(false)
					} else if recorder.Saving() {
						recorder.SavingHint()
					} else {
						shots.Record()
					}
				})
			case proto.TRecordFailed:
				text := m.Text
				mygo.RunOnMain(func() { recorder.Failed(text) })
			case proto.TRecordStarted:
				mygo.RunOnMain(func() { recorder.Started() })
			case proto.TRecordSaved:
				log.Printf("rec: saved to %s", m.Text)
				mygo.RunOnMain(func() { recorder.Saved(m.Text) })
			case proto.TRecordCancelled:
				log.Printf("rec: cancelled by engine")
			case proto.TOcrResult:
				msg := m
				mygo.RunOnMain(func() { shots.HandleOcrResult(msg) })
			case proto.TQrResult:
				msg := m
				mygo.RunOnMain(func() { shots.HandleQrResult(msg) })
			case proto.TUiaScrollResult:
				msg := m
				mygo.RunOnMain(func() { shots.HandleUiaScroll(msg) })
			case proto.TUiaElementResult:
				msg := m
				mygo.RunOnMain(func() { shots.HandleUiaElement(msg) })
			case "sticky":
				if m.Sticky != nil {
					st := *m.Sticky
					mygo.RunOnMain(func() { stickies.Open(st) })
				}
			case "stickies":
				list := m.Stickies
				mygo.RunOnMain(func() {
					for _, st := range list {
						stickies.Open(st)
					}
				})
			}
		}, func() {
			_ = client.Send(proto.Msg{T: proto.TReady, PID: os.Getpid()})
			_ = client.Send(proto.Msg{T: "get_settings"})
			_ = client.Send(proto.Msg{T: "sticky_list"})
		})
		p.ReleaseMemorySoon()
	})

	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

// quitApp is the only path that ends the host: it lets the panel and sticky
// note windows really close, which mygo requires before App.Quit proceeds.
var hostQuitting atomic.Bool

func quitApp() {
	if !hostQuitting.CompareAndSwap(false, true) {
		return
	}
	mygo.RunOnMain(func() {
		panel.SetQuitting(true)
		// 便签内容有 400ms 防抖，关窗前先落一次盘再退出。
		if hostStickies != nil {
			hostStickies.CloseAll()
		}
		mygo.App.Quit()
	})
}

func upgradeQuitTargets(args []string, pid int) bool {
	for _, arg := range args {
		if value, ok := strings.CutPrefix(arg, "--quit-for-upgrade="); ok {
			return value == strconv.Itoa(pid)
		}
	}
	return false
}

// hostStickies is the live sticky-note manager, so quitting can flush the
// debounced edits before the process goes away.
var hostStickies *panel.Stickies

// Engine capability bits from the last "caps" / show / update message. They
// stay true so an older engine cannot hide working UI.
var capsClipboard, capsScreenCapture = true, buildScreenCapture

// mergeSettings returns a fresh map: the panel keeps the map it was given, and
// later merges must not mutate it behind that view's back.
func mergeSettings(base, extra map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(extra))
	for key, value := range base {
		out[key] = value
	}
	for key, value := range extra {
		out[key] = value
	}
	return out
}
