# 原始剪贴板格式保真（P2 调研）

本轮不实现，只记录现状、风险与可行方案。目标是确认 WinPaste 在复制
Figma / Office / Adobe / Affinity 等应用的内容时，为什么可能只留下纯位图
或纯文本，以及后续怎样在不引入 WebView 的前提下保留原生多格式。

## 现状

- 读取：`services/clipboard` 通过 `arboard` 与 `win_clipboard.rs` 读取纯文本、
  CF_HTML、CF_DIB/CF_DIBV5 和 CF_HDROP。富文本只保存 HTML 快照
  （`html_content`），图片转成位图预览与文件。
- 写入：`clipboard_ops.rs` 按条目类型写 CF_UNICODETEXT、CF_HTML（含
  `StartFragment/EndFragment`）或 DIB；文件写 CF_HDROP。
- 结果：只认识公开的文本/HTML/图片/文件格式。应用私有的
  `Figma`, `Office HTML`, `Adobe PDF`, `Affinity` 等格式在监听时被丢弃，
  粘贴时自然无法还原“原生对象”，只能降级为位图或文本。

## 风险

- 大小：私有格式可能是几十 MB 的矢量/对象数据；无上限保存会撑爆 SQLite
  和内存。
- 隐私：私有格式可能带文档路径、账号、内嵌字体或作者信息，和本地优先
  定位冲突，需要明确开关与清理策略。
- 安全：直接回放未知剪贴板格式等于把任意结构化数据交给目标应用解析；
  必须只做 `SetClipboardData` 原样回放，不做反序列化。
- 兼容：`OleSetClipboard`/延迟渲染（`SetClipboardData(NULL)` +
  `WM_RENDERFORMAT`）能保存大对象，但实现复杂且与当前“复制后立即持久化”
  的流程冲突。

## 可行方案（按代价排序）

1. **保留原始格式快照（推荐先做）**：监听时用
   `EnumClipboardFormats` 记录格式名；对非文本/图片/HTML 的格式，按
   单条上限（如 4 MB）和总上限（如 64 MB）保存 `HGLOBAL` 字节。粘贴时在
   写回已知格式后再逐个 `SetClipboardData(fmt, copy)`。失败就静默回退，
   不影响纯文本/图片。
2. **延迟渲染**：数据库只存格式清单和校验和，真正粘贴时向源应用请求
   数据。需要源应用仍存活，跨重启不可用；适合作为 P3。
3. **应用级适配**：只对 Figma/Office 等白名单格式做专门映射。收益高但
   维护成本大，且与“最小依赖”冲突，不优先。

## 与当前实现的关系

- 截图/贴图/OCR 不依赖剪贴板私有格式，本轮不受影响。
- 若未来实现，`proto.rs` / `proto.go` 不需要改协议；格式快照属于引擎内部
  存储，面板只按普通条目显示。
- 默认关闭，设置项建议命名为 `app.clipboard_keep_private_formats`，
  与隐私脱敏、持久化上限一起生效。
