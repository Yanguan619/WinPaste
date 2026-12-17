# IPC 协议

> 本页描述 Go 面板与 Rust 引擎之间 IPC 的职责、契约与不变量。改字段名、消息类型或失败行为时在同一 PR 更新本页；内部重构若保持契约可不变。

## 职责与边界

- 负责：回环 TCP + 行分隔 JSON 的消息定义、字段到 JSON 键的映射、消息类型常量。
- 不负责：传输与重连（`ui/internal/ipc`、`crates/winpaste-app/src/services/ipc/link.rs` 等）、各消息的业务处理。
- 两端契约文件必须成对修改：
  - Rust：`crates/winpaste-app/src/services/ipc/proto.rs`（`Item`、`AppInfo`、`OcrWord`、`Sticky`、`Msg` 与 `mod t`）
  - Go：`ui/internal/proto/proto.go`（同名结构体与 `T*` 常量）

## 事实来源

| 部分 | 源文件 / 符号 |
| --- | --- |
| 结构体与 JSON 键 | `crates/winpaste-app/src/services/ipc/proto.rs` / `ui/internal/proto/proto.go` 的 `Item`、`AppInfo`、`OcrWord`、`Sticky`、`Msg` |
| 消息类型 | Rust `pub mod t` 常量；Go `TShow` … `TUiaElementResult` |
| 引擎侧发送与分发 | `crates/winpaste-app/src/services/ipc/mod.rs` |
| 面板侧识别与调用 | `ui/cmd/winpaste-ui/main.go`（`switch m.T`） |
| 同步守卫 | `ui/internal/proto/proto_sync_test.go` |

## 主要运行路径

1. 引擎启动 IPC 服务并把 `127.0.0.1:<port>` 写入 `%TEMP%\winpaste-ui.addr`。
2. 面板连上后发 `ready`（带 `pid`），引擎据此把前台权限交给面板窗口。
3. 引擎→面板：`show` / `update` / `hide` / `pasted` / `storage` / `sound` / `record_*` / `ocr_result` 等；面板→引擎：`paste` / `copy` / `pin` / `delete` / `search` / `set` / `get_settings` / `record_*` 等。
4. 每次改字段名或 `t` 值，两侧在同一提交修改，`go test ./internal/proto` 通过。

失败路径：面板断线由 `ui/internal/ipc` 自动重连并在连接前重读地址文件；未知 `t` 被忽略，不得 panic。

## 重要约束

- 兼容性：旧 UI 可缺省新字段——Rust 侧可选字段都带 `#[serde(default)]`，Go 侧对应 `omitempty`；不得复用已删除的 `t` 值表达新语义。
- 字段命名：Rust 字段用 `serde(rename)` 时的 JSON 键必须等于 Go 结构体的 `json` tag 名（去掉 `,omitempty`）；当前只有 `Item.kind` → `"type"` 一处 rename。
- 类型对应：`i64`↔`int64`/`int`、`bool`↔`bool`、`String`↔`string`、`Vec<T>`↔`[]T`、`Option<T>`↔指针/值加 `omitempty`；窗口句柄用十进制字符串 `window_hwnd` 传输，避免 JSON number 跨语言丢 64 位精度。
- 不变量：结构体字段集合与 `t` 常量集合在两侧完全一致（归一化后比对），由守卫测试强制。

## 失败与兼容行为

- 反序列化缺字段：Rust 带 `default` 的字段取默认值；Go 零值生效。
- 解析失败：单行失败不终止连接，按未知消息处理；访问控制 / 安全相关消息失败即拒绝。
- 旧版本兼容：新增字段只增不改；`capture_mode` 缺省按 `region` 处理。

## 验证

```powershell
cd ui
go test ./internal/proto
go test ./...
cd ..
cargo test --workspace
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/e2e.ps1
powershell -NoProfile -ExecutionPolicy Bypass -File scripts/local-ci.ps1 -Mode full
```

- 覆盖该子系统的测试：`ui/internal/proto/proto_sync_test.go`（字段名与消息常量全量比对）、`ui/internal/panel/panel_test.go`（通过注入的 `send` 回调断言消息）、`ui/cmd/winpaste-ui/main_test.go`。
- 端到端消息流：`scripts/e2e.ps1` 的 engine 阶段直接连接真实引擎 IPC（`ready`→`caps`、剪贴板→`show` 快照、`search`→`update`、`get_settings`/`set`→`settings`/`settings_changed`、`quit`），panel/settings/capture/record 阶段驱动真实宿主与引擎。
- 本地门禁：`scripts/local-ci.ps1 -Mode fast|full` 串起上述检查并写 `artifacts/verify/` 记录。

## 变更检查清单

- [ ] 已核对源码与调用方，而不只看本页
- [ ] 行为变更已更新本页或确认契约未变
- [ ] 有在旧代码上失败的新测试（行为修复）
- [ ] `go test ./internal/proto` 通过；两侧字段 / 常量无漂移
- [ ] 文档中的源文件链接与符号仍可解析
