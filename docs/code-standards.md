# 代码规范

这些规则来自本仓库的架构约束与已发生过的返工。评审逐条检查，不符合时指出对应规则。每条规则附真实证据（commit / 源码位置 / 日期）；没有证据的条目不要写进来。

## 一个改动包含什么

| 规则 | 评审看什么 | 证据 |
| --- | --- | --- |
| 一个改动只做目标需要的事。 | 每处行为变化都有理由；无关重构、额外功能和策略变更拆到独立改动。 | `896c9b6`（feat: migrate to mygo UI and in-process Rust engine）把 UI 迁移与引擎进程内化放在一次受控迁移里，之后修复都是小步 commit（`8241131`、`6ea0fa8`）。 |
| 共享契约两端同步修改。 | 改 `crates/winpaste-app/src/services/ipc/proto.rs` 的字段名 / `t` 值，必须在同一改动改 `ui/internal/proto/proto.go`；`ui/internal/proto/proto_sync_test.go` 全量比对两侧结构体 JSON 字段与消息常量。 | `proto.rs` 与 `proto.go` 文件头互相引用；`docs/subsystems/ipc-protocol.md`。 |
| 修复覆盖全部入口与同类分支。 | 从用户输入追到最终结果，列出所有调用入口与兄弟分支，一次修完，不收窄到报告的那一条路径。 | Win+V 接管修了三次：`4e02cc6`（禁用 shell 热键）→ `1618823`（改走系统热键注册）→ `83e13c6`（不再重启资源管理器）；托盘点击 `6ea0fa8` 收敛到 `toggle_window` 完整显示路径。 |
| 读取 / 解析 / 校验失败表示「未知」，不得当空值或默认值。 | 访问控制与安全校验失败即拒绝；测试覆盖文件不可读 / 损坏的路径。 | 截图代理校验同用户、同会话、同一 exe 与目录不可改写（`AGENTS.md`「截图代理」）；加密设置以 `ENC::` 前缀标记，旧便携数据同样加密。 |
| 默认值不覆盖用户显式设置。 | 构造「用户已设值」用例，验证迁移与写入保留用户值。 | `f412bcb`（空闲释放从 5 分钟放宽到 30 分钟只改默认常量，未覆盖已有设置）。 |

## 架构边界

| 规则 | 评审看什么 | 证据 |
| --- | --- | --- |
| 单进程、无 WebView / Tauri 依赖。 | 不新增 WebView2、React、Vite、Tauri 依赖；Rust 引擎以 `cdylib` 在宿主导入进程内运行，不创建窗口、不拉起 sidecar。 | `896c9b6` 迁移 commit；`AGENTS.md`「项目概述」「零窗口引擎」。 |
| 三块能力可独立裁剪，新增功能必须接入能力位。 | 新功能归入 `clipboard` / `app-search` / `screen-capture` 之一或明确不可裁剪；`caps` 消息与 Go 侧入口（分类、设置页、托盘）随能力位隐藏。 | `crates/winpaste-app/Cargo.toml` features；`AGENTS.md`「功能裁剪」。 |
| 通用控件改动贡献给 `ui-common`。 | `internal/panel/` 只保留 WinPaste 专用排版与薄适配，不在本地复制通用组件；改组件行为先改 `ui-common` 并补测试再升级依赖。 | `AGENTS.md`「组件分层」。 |

## 测试

| 规则 | 评审看什么 | 证据 |
| --- | --- | --- |
| 行为修复必须带一个在旧代码上会失败的测试。 | 还原旧代码跑测试必须出现指向行为的真实 FAIL 并写进 PR；恢复修复后通过。 | 悬停预览窗残留修了两次（`6d14155` #54、`ee0ee37` #53/#54），缺回归测试导致回潮。 |
| 单元测试不访问网络、不依赖真实用户环境与真实时钟。 | 使用临时目录、本地假服务、固定 fixture；不读写真实配置目录与真实 `%APPDATA%`；不得依赖外部程序是否运行才有意义。 | `crates/winpaste-infra/src/infrastructure/windows_api/everything_search.rs` 的 `test_search_via_http` / `test_is_everything_running` 依赖本机 Everything 状态，属待清理项（见 `LESSONS.md` 2026-12-17）。 |
| 测试检查行为而非实现，并清理自己启动的资源。 | 断言调用方可见的保证；进程、协程、定时器、异步刷新在测试返回前停止或等待。 | `ui/internal/panel/panel_test.go` 通过注入的 `send` 回调断言发给引擎的消息，不启动真实 IPC；`ui/internal/rec/rec_test.go` 纯内存测试。 |
| 高频路径改动要按调用频率与最大输入评估。 | 每次打开面板 / 轮询都会执行的新增读取、扫描、分配必须说明代价或加缓存；不能只看单次耗时。 | 历史列表性能连续修三次：`3abdb6d`（挂载时 8 次全表拉取 → 2 次）、`b1db874`（`fetchHistory` 引用不稳定触发重跑）、`f412bcb`（耗时统计放错函数）。 |
| `main` 上的失败是现在就要修的 bug。 | 不以「main 也红」「单跑能过」为基线；修根因或先开有归属的 issue。 | 通用要求，无豁免记录。 |

## 新 issue 进入流程

1. **分诊与定契约**：读 issue 全文（到最后一条评论），复现并确认是 bug / 需求 / 重复 / 待决；写清触发条件、之前 / 之后行为、验收标准与非目标。先搜重复 issue 与已有 PR；信息不足时列出已确认事实与待确认问题，不靠猜。
2. **认领与实现**：明确一位实现者负责失败测试、根因修复、自测、验证记录与文档；测试者 / 评审者不得与实现者同一人（见「评审」的独立性与单人兜底）。
3. **验证链**：实现者自测 + 本地门禁是前置；有独立测试者时由测试者验收，否则由独立评审者在被评审的 exact SHA 上复跑目标测试与全量相关套件，并故意改坏受保护代码做反向验证。自动化门禁只提供确定性检查，不算评审签字。
4. **合入与发布**：合入 / 发布者核对 reviewed SHA 与该 SHA 的门禁记录；评审后又 push 的 commit 必须重新评审；合入用绑定被评审 commit 的方式（`--match-head-commit <sha>`）。

## 验收标准

一个改动只有在下列各项都有明确记录时才合入 / 发布；写清跑了什么、打印了什么、对应哪个 commit：

1. **旧代码上失败的测试**：还原旧代码，新测试出现真实 FAIL 并写出行为；恢复后通过。
2. **隔离的测试环境**：临时目录 / 本地假服务，不碰真实 `%APPDATA%\com.winpaste.app` 与真实剪贴板。
3. **本地门禁（单一入口）**：`powershell -NoProfile -ExecutionPolicy Bypass -File scripts/local-ci.ps1 -Mode fast|full`。
   - `fast`（pre-commit）：`cargo check --workspace --all-targets`（`RUSTFLAGS=-D warnings`，0 警告）、`cargo test --workspace --all-features`、`cd ui && go vet ./... && go test -count=1 ./...`（含 `internal/proto` 协议同步守卫）。
   - `full`（pre-push / 合入 / 发布）：`fast` 全部 + Rust 7 种特性裁剪组合 + Go `noscreencapture` 构建与测试 + `scripts/build-release.ps1` + `scripts/e2e.ps1`。
   - 每步打印耗时与结果，整轮记录写入 `artifacts/verify/local-ci-<mode>-<时间戳>.md`（含 commit SHA、dirty、逐步 exit code 与耗时）；本地 full 通过记录即合并/发布证据，不要求先推云端触发。
4. **端到端**：`scripts/e2e.ps1`（由 full 门禁执行）自动覆盖引擎 IPC/剪贴板/搜索/设置、面板与设置出图、截图 CLI、录屏保存/取消与剪贴板文件。该套件使用隔离的 `TEMP`/`APPDATA`/`LOCALAPPDATA`/`USERPROFILE` 并恢复剪贴板，不依赖人工点击。仓库只用本地门禁：以 `scripts/local-ci.ps1` 通过记录为证据，不为验证触发云端 workflow。
5. **并发 / 平台**：并发路径跑 race 或等价检查；Windows 专属行为只能在真实 Windows 上验证，不做跨平台推断；无法自动化的场景必须明确写进 PR 的「未运行」表并说明原因。
6. **文档同步**：改 IPC 字段 / 消息先更新 `docs/subsystems/ipc-protocol.md`；失效的文档引用在同一改动修复。
7. **未运行的检查**必须标为「未运行」并写原因，不能省略。

## 评审

- 实现者不能是唯一评审者：评审由另一位 agent / 新会话 / 维护者执行；作者自测与门禁绿灯只是前置条件，不等于评审通过。
- 拉取 head 合到当前主干，在合并结果上跑验收；只看 diff 不算评审。
- 故意改坏被保护的代码（至少 2–4 种方式），确认新测试都能抓住（护栏测试必须能红）。
- 对照源码与事实来源，不轻信描述；检查所有入口、兄弟分支与裁剪组合。
- 文档描述与源码一致，引用的测试确实覆盖所声称行为。
- 评审发现的问题不得带病合入：修好，或在同一合并里给出有归属的 issue。
- 单人兜底：至少换一个新会话 / 新上下文复跑并评审；确实无法独立时明确标 `self-verified`（不得写成「独立评审」），且安全、数据丢失、跨平台、发布类改动必须独立评审后才能合入。
- 合并必须绑定被评审的 commit（如 `gh pr merge --match-head-commit <sha>`）；评审后又 push 需要重新评审。

## 发布

发布只有在以下条件全部成立时才算数：

- 被 tag 的 commit 有一次完成且通过的本地 full 门禁记录（`artifacts/verify/local-ci-full-*.md`，或云端 CI 绿灯；被取消的运行不算），或在其之后包含它的绿灯运行；
- tag 位于 `main` 且是远端主干的祖先，版本未被占用；
- `artifacts/release/` 安装包与便携 zip 齐全且为最新；
- 发布被标记为 Latest 且版本最高。

## 预算

- 单文件体积与高频路径成本需要有可测上限；到达上限先搬走 / 拆分 / 懒加载，再考虑上调。
- 上调预算必须由维护者明确决定并在 commit 正文写明原因。
- 缓存 key 覆盖的文件变更时，提交正文写明缓存会重建及代价，并更新对应测试。
