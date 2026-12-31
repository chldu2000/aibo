# 执行可取消的批量导入与首次恢复

Status: resolved
Blocked by: 08

## 实施范围

逐条重验来源、运行状态、目录和预览版本，调用原子保存。分别返回成功、已存在、需重新预览和失败项。首次发送沿用原生恢复与当前权限。

## 验收条件

- 混合成功、损坏、运行中、预览后变化和并发重复项，取消保留已成功项，重试不产生重复。
- 重启离线可浏览和引用。只读项禁止发送，导入不发消息，恢复失败不静默新开，来源权限不继承。

依据[历史会话导入提案](../spec.md)。完成时在本文件记录实现、测试结果与未验证事项。

## 实现说明

代码在 `internal/workbench/history_import.go`（批量导入与写入）和 `history_import_read.go`（读取、复查与转换），测试在 `history_import_test.go`，`history_import_export_test.go` 只为测试导出快照写入。

给 10 的接口：

- `Workbench.ImportHistory(ctx, picks, each)` 逐条导入，会等待来源，须在后台 goroutine 调用。`each` 逐条报告进度，返回值与 `picks` 同序。取消 `ctx` 或关闭工作台时，已写入的保留。
- 结果分为 `HistoryImported`、`HistoryExisting`（带已有会话 ID）、`HistoryOutdated`（需重新预览）、`HistoryFailed`（可用原 `HistoryPick` 重试）和 `HistoryNotTried`（取消，未写入）。
- 新增错误 `ErrHistoryStale`、`ErrImportedReadOnly`，需由 10 在外壳中措辞，此前显示英文原文。

给 11 的包内函数：

- `readHistory`：锁外完整读取一条原生会话，校验 ID、来源、版本和目录，返回带 `HistoryTimeline` 的 `historyReading`。
- `historyHolds`：持锁时复查工作区和 Agent 自读取后未变。
- `importedHistory`：把 `HistoryTimeline` 或 `HistoryTail` 的内容转成 `store.ImportedHistory`。
- `addImport`：复查后写入新会话，`importAs.snapshot` 用于不绑定原生会话的只读快照。
- `whileOpen`：执行可随工作台关闭而取消的工作。

规则与取舍：

- 重新预览以边界（内容摘要）为准。版本变了而内容相同时照常导入，保存新版本。来源标识变化、出现预览时未展示的疑似会话，也要求重新预览。
- 写入全程持有工作台锁，与普通会话绑定串行，再由 store 事务防止其他进程抢先。同一工作区、同一 Agent 有一轮正在运行且尚未报告原生 ID 时，创建时间不明或不早于该轮的原生会话按运行中处理，稍后可重试。
- 新会话使用工作台的默认模式，不带来源的规则、目录和模型。标题取来源标题，没有时取首条用户消息。来源不支持恢复时只读。
- 只读导入在发送、排队、插话、压缩、重试和启动原生会话处都拒绝。目标与模式沿用原有的 `ErrReadOnlySession`。「重试」不会把导入来的用户消息发给 Agent。

## 测试结果

验收命令为  `go test ./internal/workbench` 和 `scripts/check.sh`。

## 没有验证

- 只用假 Agent 编写了测试，没有连接真实的 Claude、Codex 或 ACP 来源，也没有验证真实 CLI 的首次恢复。
- 写入失败只有 07 的 store 测试，工作台层没有模拟磁盘错误。
- 写入长历史时持有工作台锁，期间其他会话的事件会等待，没有测量耗时。
- 恢复成功但 Agent 报告了另一个原生 ID 时，沿用现有行为：记为新的当前原生会话，不提示。需由适配器核对 ID。
- `readHistory` 与 08 的 `previewHistory` 有重复的校验，为避免改动 08 没有合并。

## Comments

Codex 验收记录。工作台批量导入与只读限制测试通过。 合并快照常规测试和 memprof 通过，缺少 gcc，未运行竞态检测。
