<p align="center">
  <img src="landing/logo.png" alt="WinPaste" width="64" height="64">
</p>

<h1 align="center">WinPaste</h1>

<p align="center">
  一款快速、轻量的 Windows 剪贴板增强工具，完美替代 <kbd>Win+V</kbd>。
</p>

<p align="center">
  <a href="https://github.com/eq1024/WinPaste/blob/main/LICENSE"><img src="https://img.shields.io/badge/协议-GNU-orange" alt="License"></a>
  <img src="https://img.shields.io/badge/平台-Windows%2010%20%7C%2011-blue" alt="Platform">
</p>

<p align="center">
  <a href="https://eq1024.github.io/WinPaste/">官网</a> ·
  <a href="https://github.com/eq1024/WinPaste/releases/latest">下载</a> ·
  <a href="#-功能特性">功能</a> ·
  <a href="#-开发">开发</a>
</p>

---

## ✨ 功能特性

**极速搜索。** 按 <kbd>Ctrl+F</kbd> 或 <kbd>/</kbd> 聚焦搜索框。支持按内容、类型、标签筛选。输入即搜，零延迟。

**智能光标追踪。** 通过 Windows UIAutomation 接口精准获取光标位置，即使在 Chrome、VS Code、Electron 等传统 API 失效的自绘引擎应用中也准确定位。面板始终出现在你需要的地方。

**多格式捕获。** 纯文本、富文本 HTML、图片、文件路径、GIF 动图——全部捕获并标注来源应用。图片直接持久化入库，缩略图异步加载，再多图片也流畅不卡；复制文件条目后可直接在记事本、终端等纯文本窗口粘贴为路径列表。

**失效条目管理。** 源文件被移动或删除的图片、文件记录会自动标记「已删除或移动」，不再显示破图；清理历史时可一键「清除全部」或仅清除已失效的记录。

**隐私保护。** 自动检测并脱敏手机号、身份证、邮箱和密码。支持自定义正则规则。敏感数据 AES 加密存储。

**全键盘操作。** 方向键导航，<kbd>回车</kbd> 粘贴，<kbd>Ctrl+Shift+0-9</kbd> 快速粘贴最近 10 条——无需鼠标。

**顺序粘贴模式。** 多条内容加入队列，一键逐条粘贴。适合填表、批量结构化数据场景。

**置顶与贴图。** 常用条目一键置顶。可将任意内容独立悬浮，切换应用时始终可见。

**Fluent Design 主题。** 深色、浅色或跟随系统。Windows 11 Mica 毛玻璃、Win10 亚克力效果。字体大小、紧凑模式、边框均可自定义。

**多语言。** 简体中文 · English · 繁體中文

## 🎯 使用方式

1. **复制** — WinPaste 在后台静默记录每次剪贴板变化。
2. **呼出** — 按 <kbd>Win+V</kbd>（或自定义快捷键），面板跟随光标弹出，不抢焦点。
3. **粘贴** — 方向键导航，输入即搜，<kbd>回车</kbd> 粘贴。

### 命令行截图

安装版会把安装目录下的 `bin` 加入当前用户 `PATH`。默认启动行为不变，带子命令时仍由同一个 `WinPaste.exe` 执行 CLI：

```powershell
winpaste capture geek.exe --output shot.png
winpaste capture geek -o shots/geek.png
winpaste capture --output shot.png geek.exe
```

进程名不区分大小写，可省略 `.exe`。命令按进程查找主顶层窗口并保存 PNG，不需要目标窗口处于活动状态或位于最前；多个窗口时优先选择可见、非工具窗口、非最小化且面积最大的窗口。默认输出为当前目录的 `shot.png`，成功时在标准输出打印保存的绝对路径。

- 最小化窗口会以不激活窗口的方式临时恢复，截取后再重新最小化。目标程序以管理员身份运行时，如果 WinPaste 宿主已以管理员身份运行，命令行会直接复用其内置截图代理，不再弹 UAC；否则才回退到一次 UAC 提权，取消提权则截图失败。
- 某些 GPU 加速或 Electron 应用在隐藏后不再渲染，此时可能只能得到全黑图像，命令行会在标准错误输出警告。
- 便携版运行 `bin\winpaste.cmd` 即可使用相同命令；如需直接输入 `winpaste`，手动把便携版的 `bin` 目录加入 `PATH`。

如果希望托盘继续保持普通权限、同时让普通终端里的 CLI 无需重复 UAC 即可截管理员窗口，可以安装可选的隐藏截图代理：

```powershell
winpaste capture-broker install
winpaste capture-broker status
winpaste capture-broker uninstall
```

代理仍是同一个 `WinPaste.exe` 的隐藏高权限角色，由计划任务在用户登录时启动。它只接受“按进程截图”请求并返回 PNG 字节，不接受输出路径、命令执行或其他操作；CLI 负责按自己的权限写文件。代理只允许当前用户、当前会话和同一可执行文件的连接。

为避免普通用户可替换的程序变成持久化提权入口，`capture-broker install` 会检查普通权限令牌能否改写程序及其目录；用户可写目录会直接拒绝安装，需要把 WinPaste 安装在管理员保护的位置。安装器卸载时会自动清理该代理任务。

## 📦 安装

从 [Releases](https://github.com/eq1024/WinPaste/releases/latest) 下载最新版本：

> 需要 Windows 10 或 11，x64。安装包支持按当前用户或所有用户安装。

## 🛠 开发

```bash
# 前置：Rust、Go 1.27+、mygo

# 编译 Rust 引擎到 ui/resources/winpaste-engine.dll
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/build-engine.ps1

# 开发：面板热重载，自动连接已运行引擎或加载 DLL
cd ui; mygo dev

# 发布：安装包 + 便携 zip（引擎、宿主、面板一起构建）
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/build-release.ps1

# 一键构建产物：
# artifacts/release/WinPaste_<版本>_x64-setup.exe  安装版
# artifacts/release/WinPaste_<版本>_x64-portable.zip 便携版

# 仅检查
cargo check --workspace # Rust 检查 (在仓库根目录，要求 0 警告)
go build ./...          # Go 面板检查 (在 ui/ 下)
```

发布脚本检测到 `upx` 时会用 `-9` 压缩引擎 DLL；宿主 EXE 保持普通 PE 以缩短安装解压时间。需要未压缩产物排障或签名时加 `-NoCompression`。

`mygo dev` 没有 `--addr` 时先读 `%TEMP%\winpaste-ui.addr` 附着到已在运行的引擎，
找不到就把 Rust 引擎 DLL 加载进当前进程（优先 `target/{debug,release}`，其次 resources 里的
`winpaste-engine.dll`）。引擎把实际端口写进这个文件，所以热重载
换进程也能重连。**开发模式不会再静默显示样例数据**：找不到引擎会报错；
需要纯 UI 调试时显式设置 `WINPASTE_UI_DEMO=1`。`WINPASTE_UI_ADDR` 可指定地址，
`WINPASTE_ENGINE_DLL` 可指定引擎 DLL 路径。

## 🏗 架构

| 层 | 技术栈 |
|-------|-------|
| 宿主 + 面板 | Go + mygo 原生自绘（`ui/`，托盘、单实例、全部界面） |
| 引擎 | Rust（无 Tauri，进程内 `winpaste-engine.dll`） |
| 进程通信 | 回环 TCP + 行分隔 JSON |
| 数据库 | SQLite（WAL 模式） |
| 加密 | Windows DPAPI + AES |
| 输入 | `WH_KEYBOARD_LL` / `WH_MOUSE_LL` 底层钩子 |
| 光标定位 | UIAutomation 接口（兼容 Chrome、VSCode、Electron） |
| 打包 | mygo build（NSIS 安装包 + 便携目录/zip） |

**关键架构决策：**
- **`WS_EX_NOACTIVATE`** 窗口样式——面板弹出不抢焦点
- **SSOT 单一事实源状态机**（Rust）——彻底消除竞态，不再有修饰键卡死
- **非阻塞钩子**——回调即发即忘，繁重任务移交异步 Tokio Worker
- 零遥测、零注册、零冗余

## 📄 协议

GNU General Public License。灵感来源于 [Tiez](https://github.com/jimuzhe/tiez-clipboard)。

---

<p align="center">
  <sub>以 Rust、Go/mygo 和对细节的关注构建。</sub>
</p>
