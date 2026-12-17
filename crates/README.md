# WinPaste Rust workspace

引擎拆分为三个 crate，依赖方向固定为 `winpaste-app → winpaste-infra → winpaste-core`。

| crate | 职责 |
| --- | --- |
| `winpaste-core` | `error`、`domain`、`logger`、`app_state`、`global_state`、最小 `runtime`（状态表、tokio、消息循环、全局热键） |
| `winpaste-infra` | SQLite 仓库与迁移、Win32 封装（窗口跟踪、UIA、Everything、Shell 缩略图、剪贴板）、AES 加密 |
| `winpaste-app` | 应用装配（setup/hooks/commands）、剪贴板/录屏/OCR/IPC 服务与 `winpaste-engine.dll`（保留 `winpaste-app.exe` 开发入口） |

约定：

- `winpaste-core` 不依赖上层；`runtime::shortcut` 通过 `set_handler` 接收应用层回调，避免反向依赖。
- `winpaste-app` 的默认 feature 是 `clipboard,app-search,screen-capture`；需要全开时用 `--all-features`（会额外带上 `portable`、`dhat-heap`）：
  - `clipboard` — 剪贴板监听、去重/加密、历史与粘贴注入；关闭后退化为无剪贴板历史的面板（标签/便签/设置仍在）。
  - `app-search` — 应用扫描与图标提取（`search-app` 是等价别名）；`portable` 仍为可选，不参与默认组合。
  - `screen-capture` — 录屏、截图 UIA 辅助与 OCR/二维码，同时启用 `weezl`、`rqrr` 两个可选依赖。
- `app-search` / `portable` 转发给 `winpaste-infra`；`clipboard` 与 `screen-capture` 只在 `winpaste-app` 内生效。
- 构建产物统一在仓库根目录 `target/`；`scripts/build-engine.ps1` 把 `target/<profile>/winpaste_engine.dll` 复制为 `ui/resources/winpaste-engine.dll`。
