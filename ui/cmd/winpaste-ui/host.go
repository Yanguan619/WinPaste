package main

import (
	_ "embed"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	"github.com/winpaste/ui/internal/proto"
	"github.com/winpaste/ui/internal/shot"
)

//go:embed tray.png
var trayPNG []byte

var engineDLL *syscall.LazyDLL
var engineStopProc *syscall.LazyProc
var engineStarted atomic.Bool

func engineAddrFile() string {
	return filepath.Join(os.TempDir(), "winpaste-ui.addr")
}

func readEngineAddr() string {
	b, err := os.ReadFile(engineAddrFile())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func engineReachable(addr string) bool {
	if addr == "" {
		return false
	}
	conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func runningEngine() string {
	addr := readEngineAddr()
	if engineReachable(addr) {
		return addr
	}
	return ""
}

func waitForEngine(timeout time.Duration) string {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if addr := runningEngine(); addr != "" {
			return addr
		}
		time.Sleep(150 * time.Millisecond)
	}
	return ""
}

// ensureEngine loads the Rust engine DLL into this process. Development builds
// may first attach to a separately launched engine for hot-reload workflows.
// Installed single-instance builds always own their engine in-process, so a
// stale address file can never turn them back into a two-process client.
func ensureEngine() string {
	if mygo.IsDev() {
		if addr := runningEngine(); addr != "" {
			log.Printf("host: attaching to running engine at %s", addr)
			return addr
		}
	}
	if os.Getenv("WINPASTE_ENGINE_NO_SPAWN") != "" {
		return ""
	}
	dllPath := engineDLLPath()
	if dllPath == "" {
		log.Print("host: Rust engine DLL not found")
		return ""
	}
	_ = os.Remove(engineAddrFile())

	host, _ := os.Executable()
	_ = os.Setenv("WINPASTE_UI_NO_SPAWN", "1")
	_ = os.Setenv("WINPASTE_HOSTED", "1")
	_ = os.Setenv("WINPASTE_HOST_EXE", host)
	if mygo.IsDev() {
		// The engine must not point autostart at the throwaway dev binary.
		_ = os.Setenv("WINPASTE_DEV", "1")
	}
	dll := syscall.NewLazyDLL(dllPath)
	if err := dll.Load(); err != nil {
		log.Printf("host: cannot load engine DLL %s: %v", dllPath, err)
		return ""
	}
	startProc := dll.NewProc("winpaste_engine_start")
	if err := startProc.Find(); err != nil {
		log.Printf("host: engine DLL has no winpaste_engine_start: %v", err)
		return ""
	}
	stopProc := dll.NewProc("winpaste_engine_stop")
	if err := stopProc.Find(); err != nil {
		log.Printf("host: engine DLL has no winpaste_engine_stop: %v", err)
		return ""
	}
	r1, _, callErr := startProc.Call()
	if r1 != 0 {
		log.Printf("host: engine start failed (code %d, last error %v): %s", r1, callErr, dllPath)
		return ""
	}
	engineDLL = dll
	engineStopProc = stopProc
	engineStarted.Store(true)
	log.Printf("host: engine loaded in-process: %s (pid %d)", dllPath, os.Getpid())

	if addr := waitForEngine(15 * time.Second); addr != "" {
		return addr
	}
	log.Print("host: engine did not publish its address")
	stopEngine()
	return ""
}

func engineDLLPath() string {
	if p := os.Getenv("WINPASTE_ENGINE_DLL"); p != "" {
		if fileExists(p) {
			return p
		}
		log.Printf("host: WINPASTE_ENGINE_DLL does not exist: %s", p)
	}

	// In development the freshly built cargo target is the source of truth:
	// `mygo dev` also copies ui/resources beside the panel, but that copy can
	// be stale (and on some machines only the target keeps a normal integrity
	// level, which the engine needs to write its log and address file).
	if mygo.IsDev() {
		for _, p := range []string{
			filepath.Join("target", "debug", "winpaste_engine.dll"),
			filepath.Join("..", "target", "debug", "winpaste_engine.dll"),
			filepath.Join("target", "release", "winpaste_engine.dll"),
			filepath.Join("..", "target", "release", "winpaste_engine.dll"),
		} {
			if abs, err := filepath.Abs(p); err == nil && fileExists(abs) {
				return abs
			}
		}
	}

	var dirs []string
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		dirs = append(dirs, wd, filepath.Dir(wd))
	}
	for _, dir := range dirs {
		for _, name := range []string{"winpaste-engine.dll", "winpaste_engine.dll"} {
			for _, p := range []string{
				filepath.Join(dir, name),
				filepath.Join(dir, "resources", name),
			} {
				if fileExists(p) {
					return p
				}
			}
		}
	}

	for _, p := range []string{
		filepath.Join("resources", "winpaste-engine.dll"),
		filepath.Join("target", "debug", "winpaste_engine.dll"),
		filepath.Join("target", "release", "winpaste_engine.dll"),
		filepath.Join("..", "target", "debug", "winpaste_engine.dll"),
		filepath.Join("..", "target", "release", "winpaste_engine.dll"),
	} {
		if abs, err := filepath.Abs(p); err == nil && fileExists(abs) {
			return abs
		}
	}
	return ""
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func stopEngine() {
	if !engineStarted.Swap(false) {
		return
	}
	if engineStopProc != nil {
		_, _, _ = engineStopProc.Call()
	}
}

// setupHostTray owns the tray now that the Go process hosts the app: the Rust
// engine runs headless in hosted mode.
// hostTray is the single tray created at startup; settings can hide/show it.
var hostTray *mygo.Tray

// trayVisible remembers the last applied state so a slider drag (one settings
// push per step) does not rebuild the tray icon every time.
var trayVisible = true

func setupHostTray(send func(proto.Msg) error, shots *shot.Manager) *mygo.Tray {
	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:      "winpaste",
		Icon:    trayPNG,
		ToolTip: "WinPaste",
		Menu:    hostMenu(send, shots),
	})
	if err != nil {
		log.Printf("host: tray unavailable: %v", err)
		return nil
	}
	tray.OnClick(func() {
		_ = send(proto.Msg{T: "hosted_toggle"})
	})
	return tray
}

// applyTrayVisibility follows app.hide_tray_icon. Hidden tray + hidden panel
// is a valid state: the global hotkey is the way back in.
func applyTrayVisibility(settings map[string]string) {
	if hostTray == nil {
		return
	}
	want := settings["app.hide_tray_icon"] != "true"
	if want == trayVisible {
		return
	}
	trayVisible = want
	hostTray.SetVisible(want)
}

// hostMenu rebuilds the tray menu; pin groups change at runtime, so the menu
// is regenerated instead of keeping stale group labels.
func hostMenu(send func(proto.Msg) error, shots *shot.Manager) *mygo.Menu {
	panelLabel := "显示剪贴板面板"
	if !capsClipboard {
		panelLabel = "打开 WinPaste 面板"
	}
	items := []*mygo.MenuItem{
		{Label: panelLabel, Click: func(*mygo.MenuItem, *mygo.Window) {
			_ = send(proto.Msg{T: "hosted_show"})
		}},
	}
	if buildScreenCapture && capsScreenCapture {
		items = append(items,
			&mygo.MenuItem{Label: "截图", Click: func(*mygo.MenuItem, *mygo.Window) {
				_ = send(proto.Msg{T: "capture"})
			}},
			&mygo.MenuItem{Label: "录屏", Click: func(*mygo.MenuItem, *mygo.Window) {
				_ = send(proto.Msg{T: "record"})
			}},
			&mygo.MenuItem{Label: "快速录制（MP4）", Click: func(*mygo.MenuItem, *mygo.Window) {
				if shots != nil {
					mygo.RunOnMain(shots.RecordQuick)
				}
			}},
		)
		if shots != nil {
			items = append(items, mygo.Separator())
			items = append(items, shots.PinMenu()...)
		}
	}
	items = append(items,
		&mygo.MenuItem{Label: "设置…", Click: func(*mygo.MenuItem, *mygo.Window) {
			_ = send(proto.Msg{T: "settings"})
		}},
	)
	if !isElevated() && !mygo.IsDev() {
		items = append(items, &mygo.MenuItem{Label: "以管理员身份重启…", Click: func(*mygo.MenuItem, *mygo.Window) {
			_ = send(proto.Msg{T: "restart_admin"})
		}})
	}
	items = append(items,
		mygo.Separator(),
		&mygo.MenuItem{Label: "退出 WinPaste", Click: func(*mygo.MenuItem, *mygo.Window) {
			_ = send(proto.Msg{T: "quit"})
			stopEngine()
			quitApp()
		}},
	)
	return mygo.NewMenu(items)
}
