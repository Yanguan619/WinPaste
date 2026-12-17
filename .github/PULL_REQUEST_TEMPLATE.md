## 目标与非目标

- 目标：
- 非目标：
- 关联 issue / 分诊结论（bug / 需求 / 重复 / 待决）：
- 触发条件与验收标准：

## 行为变化

触发条件 → 之前 → 之后：

-

## 旧代码上会失败的测试

- 测试名：
- 旧代码上的失败信息：
- 恢复修复后的结果：

## 验证记录（被验证的 commit：`<SHA>`）

| 检查 | 命令 | 结果 |
| --- | --- | --- |
| Rust 静态检查 | `cargo check --workspace`（0 错误 0 警告） | |
| Rust 测试 | `cargo test --workspace` | |
| Go 静态检查 | `cd ui && go vet ./...` | |
| Go 测试 | `cd ui && go test ./...` | |
| 共享契约守卫 | `cd ui && go test ./internal/proto` | |
| 本地门禁（full） | `powershell -File scripts/local-ci.ps1 -Mode full` | |
| 构建（本机 + 目标平台） | `scripts/build-release.ps1` | |
| 端到端回归 | `powershell -File scripts/e2e.ps1` | |
| 并发 / race | | |
| 人工真机验证（仅自动化覆盖不到的边界） | | |

## 未运行的检查及原因

-

## 文档更新

- 更新的契约 / 规范文档：
- 或：本次为内部重构，契约未变

## 评审与合入

- 实现者：
- 被评审的 head：`<SHA>`
- 独立评审者（不得为实现者；写明人或会话 / 上下文方式）：
- 评审在合并结果上复跑：是 / 否，命令与结果
- 已故意改坏代码验证测试会红（至少 2–4 种方式）：是 / 否，说明
- 若只有 self-verified（无独立评审人）：原因说明（安全 / 数据丢失 / 跨平台 / 发布改动不能用 self-verified 代替独立评审）
- 合入方式：`--match-head-commit <SHA>`（或等价机制）

## 风险与回滚

- 已知风险：
- 回滚方式：
