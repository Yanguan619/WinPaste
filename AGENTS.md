# 项目文档

This file provides guidance to coding agents working in this repository.

## 工程规范（改动前必读）

- 行为与评审规则：`docs/code-standards.md`（含「新 issue 进入流程」与角色独立性）
- 历史教训与复盘规则：`LESSONS.md`
- 子系统契约：`docs/subsystems/README.md`（改 IPC / 截图代理等子系统前先读对应文档）
- 行为修复先写一个在旧代码上会失败的测试；提交/PR 里记录实际运行的命令、结果与被验证的 commit SHA，没跑的检查明确写「未运行」。
- 共享契约（`proto.rs` ↔ `proto.go`）字段名与 `t` 值必须同一次改动两边同步，`ui/internal/proto` 的同步守卫测试会拦截漂移。
- 本地门禁：`powershell -NoProfile -ExecutionPolicy Bypass -File scripts/local-ci.ps1 -Mode fast|full`（`fast` 供 pre-commit，`full` 供 push/合入/发布；记录在 `artifacts/verify/`）；仓库只用本地门禁，不为验证触发云端 workflow；hooks 用 `git config core.hooksPath .githooks` 启用。
- 实现者自测不等于评审：合入前由独立评审者（另一位 agent / 新会话 / 维护者）在合并结果上复跑并绑定被评审 commit；做不到时明确标 `self-verified`（安全、数据丢失、跨平台、发布改动必须独立评审）。
- 接口、状态迁移、兼容性或失败行为发生变化时，在同一改动里更新对应文档。

## 项目概述

WinPaste 是一个 Windows 剪贴板增强工具，用来替代系统自带的 `Win+V`：在光标位置弹出一个轻量、不抢焦点的面板。仓库不包含 WebView2 / React / Vite 前端，也**不依赖 Tauri**。

运行时只有一个进程：

- **Go 宿主 + 面板（`WinPaste.exe`，`ui/`）** — mygo 原生自绘，进程启动时加载同目录的 `winpaste-engine.dll`。负责托盘、单实例以及面板、设置、标签、便签、截图/录屏界面。
- **Rust 引擎（`winpaste-engine.dll`，`crates/`）** — 以 `cdylib` 形式在宿主导入进程内运行，不创建额外进程。Cargo workspace 分为 `winpaste-core`（基础类型/状态/最小运行时）、`winpaste-infra`（SQLite 仓库与 Win32 基础设施）、`winpaste-app`（业务服务、应用装配、DLL 入口与开发用二进制 `winpaste-app.exe`）。负责热键、剪贴板监听与解析、去重/加密/预览、SQLite、粘贴注入 `SendInput`、Everything 搜索和回环 IPC 服务。

## 构建与运行

```powershell
# 1. 编译 Rust 引擎到 ui/resources/winpaste-engine.dll（默认 release）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/build-engine.ps1

# 2. 开发：面板热重载，自动发现 DLL 或附着到已运行引擎
cd ui
mygo dev

# 3. 发布：引擎 + 宿主 + NSIS 安装包 + 便携 zip
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/build-release.ps1

# 排障/签名前可生成不压缩版本
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/build-release.ps1 -NoCompression

# 仅构建宿主与安装包（引擎需已就绪）
cd ui
mygo build
```

产物：

- `ui/dist/windows-amd64/winpaste-setup-<version>-amd64.exe` — NSIS 安装包
- `ui/dist/windows-amd64/` — `WinPaste.exe` + `winpaste-engine.dll`
- `artifacts/release/WinPaste_<version>_x64-setup.exe`
- `artifacts/release/WinPaste_<version>_x64-portable.zip`

检查：

- Rust：在仓库根目录 `cargo check --workspace` / `cargo test --workspace`。`cargo check` 必须 0 错误、0 警告。
- Go：在 `ui/` 下 `go build ./...` / `go test ./...`。

发布脚本在系统存在 `upx` 时只对引擎 DLL 做 UPX `-9` 压缩；宿主 EXE 保持普通 PE，避免 Defender 在安装解压阶段花数秒扫描 UPX 壳。

### 功能裁剪

Rust 引擎用 `clipboard` / `app-search` / `screen-capture` 三个 feature（默认全开），Go 面板只有截屏/录屏有一个编译开关：

```powershell
# UI 不带截图/录屏包（shot/rec 换成桩实现）
cd ui
go build -tags noscreencapture ./...
$env:GOFLAGS='-tags=noscreencapture'; mygo dev

# 发布时同时裁剪引擎和 UI
powershell -File scripts/build-release.ps1 -EngineFeatures 'clipboard,app-search' -GoTags noscreencapture
```

剪贴板与截屏开关不只是编译期：引擎在 `ready` 后发送 `caps` 消息（`clipboard` / `screen_capture` / `app_search`），面板据此隐藏分类、设置页和托盘入口。`clipboard` 无法在 Go 侧整包裁掉，因为面板本身就是剪贴板界面，所以走运行时能力位。

### 开发模式

`mygo dev` 启动的进程既是宿主也是面板。`main.go` 在没有 `--addr` 时会：

1. 读取 `%TEMP%\winpaste-ui.addr`，能连上就附着到已在运行的引擎（用于开发热重载）；
2. 否则依次查找 `WINPASTE_ENGINE_DLL`、开发模式的 `target/{debug,release}/winpaste_engine.dll`、exe 同级（含 `resources/`）、当前目录，并把 DLL 加载进当前进程；
3. DLL 在进程内启动 IPC 服务，把实际回环端口写进同一个地址文件，面板读取并连接。

因此 `mygo dev` 默认就是真实数据，**不再回退到样例数据**。只有显式设置 `WINPASTE_UI_DEMO=1` 才画假数据；找不到引擎会直接报错退出。

DLL 模式由 Go 宿主拥有进程生命周期，不再拉起或托管 sidecar；`winpaste_engine_stop` 只注销热键、卸载 Win32 钩子并刷新队列，不调用 `FreeLibrary`。开发模式下 `WINPASTE_DEV=1` 会阻止把开机自启写到临时 dev exe 上。

## 架构

### 进程与生命周期

- Go 宿主持有托盘和单实例锁（`mygo.App.RequestSingleInstanceLock`，开发实例名为 `WinPaste Dev`）。第二次启动会把 `hosted_show` 发给已有实例。
- 宿主用 `LoadLibrary` 加载 DLL，传入 `WINPASTE_UI_NO_SPAWN=1`、`WINPASTE_HOSTED=1`、`WINPASTE_HOST_EXE=<宿主 exe>`，再调用导出函数 `winpaste_engine_start()`；整个应用只保留一个 PID。
- DLL 启动 IPC 服务后发布 `%TEMP%\winpaste-ui.addr`。宿主/开发面板用地址文件连接，断线自动重连；引擎换端口也无需重启面板。
- 退出：宿主托盘“退出 WinPaste”发 `quit`，调用 `winpaste_engine_stop()`，再调用 `mygo.App.Quit()`；`OnWillQuit` 同样兜底停止引擎。

### IPC

- 回环 TCP + 行分隔 JSON，协议两端 `crates/winpaste-app/src/services/ipc/proto.rs` 与 `ui/internal/proto/proto.go` 必须同步（字段名、`t` 值）。
- 典型消息：`show` / `update` / `hide` / `pasted` / `paste` / `copy` / `pin` / `delete` / `get_settings` / `set` / `settings` / `sticky*` / `capture` / `record`。
- 宿主→引擎控制消息：`hosted_toggle`、`hosted_show`、`hide`、`capture`、`record`、`settings`、`quit`。
- 面板连接后发 `ready`（带 `pid`）；引擎用该 pid 调用 `AllowSetForegroundWindow`，并按 pid 找到面板窗口置前。

### 面板（`ui/`）

- `cmd/winpaste-ui/main.go` — 最前方分流 CLI/安装器内部命令，再处理参数、宿主/面板模式、单实例、IPC 分发；CLI 不获取单实例锁，也不拉起引擎。
- `internal/cli/` — 命令行 `capture`、按进程筛选主窗口与 PNG 输出、可选的高权限截图代理（`capture-broker`）、按需 UAC 兜底，以及安装器用于维护用户 `PATH` 的内部命令。
- `cmd/winpaste-ui/host.go` — 查找并加载引擎 DLL、调用启动/停止导出、地址文件与托盘菜单。
- `internal/panel/` — panel.go 列表与顶栏、card.go 卡片、settings.go 设置、tags.go 标签管理、sticky.go 便签、theme.go 配色、icons.go 图标。
- `internal/ipc/` — 重连客户端；`NewFromFile` 每次连接前重读地址文件。

组件分层：

- **通用或实现复杂的控件贡献给 `ui-common`**（`github.com/Yanguan619/ui-common/mygo/ui-common`，源码在 `E:\Projects\ui-common\mygo\ui-common`），再在面板里以 `fluent.*` 调用，例如对话框、开关、滑杆、下拉、标签、提示、分段控件。
- `internal/panel/` 只保留 WinPaste 专用的排版、数据绑定和薄适配；不要在本地复制一份通用组件实现。组件行为/样式改动先改 `ui-common` 并补测试，再升级依赖验证。

mygo 要点：

- 可点击元素必须用 `Element.OnClick(fn)`（它才置 `flagClickable`），裸 `Row` 上读 `Clicked()` 永远为 false。
- 半透明容器背景会渲染成亮白，所以半透明色都在 `theme.go` 里预先混合成不透明色。
- 窗口材质透不出来：自绘面板的合成表面始终不透明白底，DWM 的 Acrylic/Mica 到不了画面。悬浮质感用 `WINPASTE_UI_MICA=1` 的模糊截屏模拟（`backdrop_windows.go`，默认关）。

### 引擎（`crates/`）

- **`winpaste-core`** — `error`、`domain`、`logger`、`app_state`、`global_state`、`runtime`（状态表、tokio runtime、主线程消息循环、`rfd` 选目录、`RegisterHotKey` 全局快捷键；快捷键回调由应用层通过 `shortcut::set_handler` 注册，避免反向依赖）。
- **`winpaste-infra`** — `database`、`migration`、`infrastructure`（SQLite 仓库与迁移、Win32 封装：窗口跟踪、UIA 光标、Everything、Shell 缩略图、剪贴板、AES 加密）。
- **`winpaste-app`** — `lib.rs`、`main.rs`、`app/`（setup、hooks、commands、window_manager）、`services/`（剪贴板、录屏、OCR、IPC、贴图/长截图相关服务）；同时产出 `cdylib` `winpaste_engine.dll` 与开发用二进制 `winpaste-app.exe`。默认 feature 为 `clipboard` / `app-search`（别名 `search-app`）/ `screen-capture`，三者可单独关闭后编译；全开直接用 `--all-features`，`app-search` / `portable` 会转发到 `winpaste-infra`。

- **`lib.rs`** — DLL 导出 `winpaste_engine_start()` / `winpaste_engine_stop()`；启动时初始化 runtime、setup、数据库、服务、钩子与 IPC，非阻塞返回，不接管 Go/mygo 的消息循环。`main.rs` 只调用 `run_cli()` 保留独立开发/诊断入口。
- **`runtime/`**（`winpaste-core`）— 替代 Tauri 的最小运行时：状态表、tokio runtime、主线程消息循环、`rfd` 选目录、`RegisterHotKey` 全局快捷键（`shortcut.rs`）。`AppHandle::emit` 是兼容用的 no-op；Go 面板走 IPC。
- **`app/setup.rs`** — 数据目录、数据库、设置、状态、剪贴板服务、IPC、Win32 钩子。托盘已移到 Go 宿主。
- **`app/hooks/mod.rs`** — `WH_KEYBOARD_LL` / `WH_MOUSE_LL` 回调 + 异步输入 worker：Win+V 拦截、`Ctrl+Shift+0-9` 快速粘贴、鼠标中键、粘贴音效、钩子看门狗。
- **`app/window_manager.rs`** — 引擎侧 `ipc::toggle` / `ipc::show`、焦点归还、释放 Win 键。
- **`app/commands/`** — 供 IPC 和后台服务直接调用的命令模块；不再有 `#[tauri::command]` / `invoke`。
- **`services/ipc/`** — TCP 链路、消息分发、快照推送、hosted 控制消息。
- **`services/clipboard/`** — 剪贴板监控、去重、隐私脱敏、预览、富文本快照、持久化。
- **`services/recorder/`** — 录屏。`capture_dxgi.rs` 走 DXGI Desktop Duplication（帧率按显示器刷新率取：≥90Hz 面板 90fps，否则 60fps；光标 CPU 合成；整屏纹理留一份在 GPU 上，每帧按当前运镜窗口重裁，静态页面移动鼠标也能运镜）；`capture.rs` 是 GDI `BitBlt` 兜底（跨屏选区、无 D3D、RDP 时自动切换并降到 30fps，录制中途失效也会就地降级）；`camera.rs` 是 1.5x 跟随运镜，选区超过 1080p 时自动加大倍率，保证编码分辨率与采集分辨率 1:1；`encode.rs` 用 Windows 自带 Media Foundation 编码 H.264（不依赖 ffmpeg，码率按 `√fps` 增长，1080p60≈9.3Mbps / 90≈11.4Mbps）；停止录制默认直接落盘 MP4（已编码，仅移动文件），GIF/WebP 只在导出面板显式选择时才按时间戳抽 10fps 转码，且只对采样帧做转换。`gif.rs` 用一次采样建全局调色板（RGB555 直方图 + median cut），再从 NV12 盒式缩放到导出尺寸直接写调色板索引（不经 RGBA 中间图）；容器自己写、LZW 用 `weezl` 按帧并行（一波 8 帧，最多 8 线程），1080p 短片在 release 下约 0.4s，峰值内存只随波次增长而不随片长增长。成片保存到 `%USERPROFILE%\Pictures\WinPaste\录屏 <日期> <时间>.<扩展名>`，同时复制文件到剪贴板并弹 Windows 系统通知（点击通知或控制条“打开文件夹”定位文件）。调参：`WINPASTE_REC_FPS=30|60|90|120`（覆盖默认值，范围 10..120）、`WINPASTE_REC_DXGI=0`、`WINPASTE_REC_AUTOZOOM=0`。Go 侧 `ui/internal/rec/` 只负责选区与录屏控制条，通过 `record_*` 消息驱动引擎。无鼠标/键盘注入的端到端自检：`WINPASTE_REC_SELFTEST="x,y,w,h,秒[,cancel|pause]"`（需同时设 `WINPASTE_UI_EXE`）。
- **`infrastructure/`**（`winpaste-infra`）— SQLite 仓库与迁移、Win32 封装（窗口跟踪、UIA 光标、Everything、Shell 缩略图）、AES 加密。
- **`app_state.rs` / `global_state.rs`**（`winpaste-core`）— 托管状态与全局原子变量（`MODIFIER_STATE`、`LAST_ACTIVE_HWND` 等 SSOT）。

核心模式：

- **SSOT**：修饰键状态、前台窗口统一收敛到 Rust 原子变量，避免竞态。
- **非阻塞钩子**：回调只把事件丢进 `mpsc`，繁重工作交给 tokio worker。
- **零窗口引擎**：Rust 不创建任何窗口，面板显示与键盘完全由 Go 进程负责。

### 快捷键

- 主切换键由 `runtime::shortcut` 的 `RegisterHotKey` 注册（默认 Win+V 或 Alt+C）。
- 注册失败时由 `WH_KEYBOARD_LL` 钩子兜底拦截 Win+V，避免弹出系统面板。
- 钩子同时处理 `Ctrl+Shift+0-9` 和鼠标中键。
- 面板内部导航与搜索由 Go 进程处理。

### 数据与自启

- 数据库：`{app_data_dir}\clipboard.db`，WAL 模式；迁移在 `infrastructure/repository/migrations.rs`。
- 默认数据目录：`%APPDATA%\com.winpaste.app`。
- `datapath.txt` 可重定向；exe 同级存在 `data\` 目录时自动进入便携模式。
- 开机自启写 HKCU Run / 计划任务，目标始终是 `WINPASTE_HOST_EXE`（Go 宿主），不是引擎。
- 敏感设置以 `ENC::` 前缀 AES 加密（便携数据目录同样使用加密；旧 `portable` cargo feature 仅保留给历史构建，不再启用）。

## 重要约束

- **仅限 Windows**：大量使用 `windows-rs` 和 Win32 API（`WH_KEYBOARD_LL`、UIAutomation 等）。
- **Go 工具链**：`ui/go.mod` 依赖 mygo；`mygo build` 会自动加 `-H windowsgui`。手工 `go build` 面板时不要省 `-H windowsgui`，否则会弹控制台。
- **单 exe CLI**：CLI 与 UI 共用 `WinPaste.exe`；安装目录只额外放置 `bin\winpaste.cmd` 作为同步等待并传递退出码的薄启动器。安装器通过 `ui/build/installer.nsh` 把 `bin` 加入当前用户 `PATH`，卸载时清理。
- **截图代理**：已提权的宿主会启动隐藏的 capture-only 命名管道；也可用 `winpaste capture-broker install` 安装独立的 `HIGHEST` 登录任务。管道 ACL 仅当前用户/SYSTEM，双方校验同用户、同会话和同一 exe。代理只回传 PNG 字节，绝不接收输出路径；安装任务前还要用普通权限令牌确认程序目录不可被用户改写，避免持久化提权。
- **引擎命名**：构建脚本把 `target/<profile>/winpaste_engine.dll` 复制为 `ui/resources/winpaste-engine.dll`。宿主默认加载这个名字，也接受 `WINPASTE_ENGINE_DLL` 覆盖路径。
- **Rust 检查必须 0 警告**；不要重新引入 Tauri、WebView2 或前端构建链。
- Release 配置：`lto = true`、`codegen-units = 1`、`opt-level = "s"`、`strip = true`、`panic = "abort"`。
- 未配置 pre-commit hooks — 提交信息格式：`type: description`（feat, fix, adjust 等）。

## 调试

- 引擎日志：`<data_dir>\winpaste.log`；`mygo dev` 下宿主/面板日志直接显示在终端。
- 地址文件：`%TEMP%\winpaste-ui.addr`，内容为 `127.0.0.1:<port>`。
- 离屏出图：`WINPASTE_UI_DEMO=1 go run ./cmd/winpaste-ui panel.png`。
- 真实数据出图：设 `WINPASTE_UI_DUMP=<path>` 后按 Win+V。
- 引擎自检：`WINPASTE_UI_SELFTEST=1`（或 `settings`）启动后自动弹出面板/设置。
- 端到端回归：`powershell -NoProfile -ExecutionPolicy Bypass -File scripts/e2e.ps1`（隔离 TEMP/APPDATA/USERPROFILE，自动覆盖引擎 IPC、面板/设置出图、截图 CLI、录屏保存与取消；CI 在上传产物前执行，禁止用人工点击代替）。
- 完整本地回归：`powershell -NoProfile -ExecutionPolicy Bypass -File scripts/local-ci.ps1 -Mode full`（静态检查 + 单测 + 特性矩阵 + 发布构建 + e2e，记录写入 `artifacts/verify/`）。
- `ui/baseline/` 是旧 WebView 前端的截图参考，不参与构建和测试。
