# 截图代理（capture broker）

> 本页描述提权截图代理的职责、权限边界与失败语义。改动相关行为时在同一 PR 更新本页；内部重构若保持契约可不变。

## 职责与边界

- 负责：以管理员权限截取目标进程的主窗口并返回 PNG 字节；客户端（普通权限的 `WinPaste.exe`）只发「进程名 + 动作」，不接收也不发送输出路径。
- 不负责：写文件、读配置、执行任意命令；不提供服务端文件系统访问。
- 两种运行形态共用同一命名管道与校验逻辑：
  - 已提权宿主随进程启动隐藏的 broker（`ServeCaptureBroker`）；
  - 可选计划任务 `WinPasteCaptureBroker`（`ONLOGON`、`HIGHEST`）独立常驻。

## 事实来源

| 部分 | 源文件 / 符号 |
| --- | --- |
| 管道服务与请求处理 | `ui/internal/cli/broker_windows.go` `serveCaptureBrokerPipe`、`handleBrokerConnection` |
| 客户端调用与回退 | `ui/internal/cli/broker_windows.go` `captureProcessViaBroker`、`callCaptureBrokerPipe`；`ui/internal/cli/cli.go` `runCapture` |
| 对端校验 | `ui/internal/cli/broker_windows.go` `verifyCaptureBrokerClient`、`verifyCaptureBrokerServer`、`verifyPipePeer` |
| 计划任务安装 / 卸载 | `ui/internal/cli/broker_task_windows.go` `installCaptureBrokerTask`、`uninstallCaptureBrokerTask` |
| 安装目录权限检查 | `ui/internal/cli/broker_location_windows.go` `ensureCaptureBrokerExecutableProtected` |
| CLI 入口 | `ui/cmd/winpaste-ui/main.go` 与 `ui/internal/cli/cli.go`（`capture-broker install|uninstall|status`、内部 `_capture-broker*`） |

## 主要运行路径

1. `WinPaste capture <process> --output <file>` 先本地尝试截图；遇到 `errElevationRequired` 走代理。
2. 客户端计算当前用户 SID + 会话号得到管道名 `\\.\pipe\WinPaste.Capture.<SID>.<session>`（`captureBrokerPipeName`）。
3. 客户端连接、校验服务端（见约束），发送长度前缀 JSON 请求：`{"version":1,"action":"capture","process":"..."}`；请求上限 16 KiB。
4. broker 校验客户端身份后，用提权令牌截取窗口 PNG，响应 JSON 元数据（`width/height/black/image_bytes`）+ 图像字节（上限 256 MiB）。
5. 客户端把 PNG 字节写入自己指定的输出路径（路径不出现在 IPC 中）。

失败路径：管道不可用（`errBrokerUnavailable`）→ 回退 `captureProcessElevated`（按需 UAC）；代理返回错误 → CLI 报错退出 1。

## 状态与迁移

| 状态 / 字段 | 含义与约束 | 写入方 | 读取方 |
| --- | --- | --- | --- |
| `brokerProtocolVersion = 1` | 请求协议版本，不匹配即拒绝 | 常量 | `handleBrokerConnection` |
| `brokerMaxRequest` 16 KiB / `brokerMaxMetadata` 64 KiB / `brokerMaxImage` 256 MiB | 单帧上限，超限拒绝 | 常量 | 管道读写与响应校验 |
| `brokerCallTimeout` 20s | 客户端调用超时 | 常量 | `callCaptureBrokerPipe` |
| 计划任务 `WinPasteCaptureBroker` | 仅安装为当前用户登录任务，权限 `HIGHEST` | `installCaptureBrokerTask` | `captureBrokerTaskInstalled` / `status` |

## 重要约束

- **管道 ACL**：安全描述符仅授予当前用户 SID 与 `SYSTEM` 完全访问（`D:P(A;;GA;;;<SID>)(A;;GA;;;SY)`）；`PIPE_REJECT_REMOTE_CLIENTS` 且单实例（`FILE_FLAG_FIRST_PIPE_INSTANCE`）。
- **对端校验**：双方必须同用户 SID、同会话、同一可执行文件路径（解析符号链接后忽略大小写比较）；服务端还要求提权令牌，客户端按场景要求代理为管理员。任何校验失败即断开 / 拒绝（失败即拒绝，不得降级放行）。
- **安装前置**：创建 `HIGHEST` 登录任务前，用普通权限令牌检查 exe 所在目录、父目录（若存在）是否可被当前用户写入（`WRITE | DELETE | WRITE_DAC | WRITE_OWNER`）；用户可改写则拒绝安装。
- **数据面**：代理只返回 PNG 字节，绝不接受输出路径；请求只接受 `ping` 与 `capture` 两个动作，`process` 去空后长度 1..1024。
- **不变量**：客户端校验响应 `image_bytes == len(data) > 0`；不把未知/解析失败当作成功。

## 失败与兼容行为

- 管道不存在 / 对端校验失败→ `errBrokerUnavailable`，客户端回退 UAC 截图，不静默返回空图。
- 请求 JSON 解析失败、版本不匹配、未知动作、进程名非法 → 返回 `ok=false` 错误响应，不执行截图。
- 服务端 `CreateNamedPipe` 遇到 `ERROR_ACCESS_DENIED` / `ERROR_PIPE_BUSY` → 视为 `ErrCaptureBrokerAlreadyRunning`（单实例）。
- 安装任务创建成功但 5 秒内 `ping` 不通 → 报错并提示任务已创建但不可达。

## 验证

```powershell
cd ui
go test ./internal/cli -run 'Broker|broker|Capture'
powershell -NoProfile -ExecutionPolicy Bypass -File ../scripts/local-ci.ps1 -Mode full
```

- 覆盖该子系统的测试：`ui/internal/cli/broker_windows_test.go`、`broker_location_windows_test.go`（使用临时管道 / 注入的 capture 函数，不触发真实 UAC）。
- 真实环境验证：已提权宿主 / 计划任务安装（`winpaste capture-broker install|status`）需管理员权限，由用户在真实安装目录验证，不纳入普通本地门禁。

## 变更检查清单

- [ ] 已核对源码与调用方，而不只看本页
- [ ] 权限 / ACL / 对端校验相关改动已评估安全影响（安全改动必须独立评审）
- [ ] 行为变更已更新本页或确认契约未变
- [ ] `go test ./internal/cli` 与本地 full 门禁通过
- [ ] 文档中的源文件链接与符号仍可解析
