# 子系统契约文档

改动下列子系统前先读对应文档，行为或契约变化时在同一改动更新：

| 子系统 | 文档 | 范围 |
| --- | --- | --- |
| IPC 协议 | [ipc-protocol.md](ipc-protocol.md) | Rust 引擎 ↔ Go 面板的行分隔 JSON 契约（`proto.rs` ↔ `proto.go`） |
| 截图代理 | [capture-broker.md](capture-broker.md) | 提权截图命名管道、对端校验与计划任务安装的权限边界 |

尚未成文但值得后续补充的高风险区域：剪贴板持久化与数据库迁移、录屏编码与导出。
