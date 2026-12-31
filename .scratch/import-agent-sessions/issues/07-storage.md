# 原子保存导入记录与原生绑定

Status: resolved
Blocked by: 06

## 实施范围

在 internal/store 保存来源、导入时间、原始时间、缺口、只读状态和消息边界。首次导入分配本地 ID，单会话整体提交。为追加提供带边界复查的原子写入。

## 验收条件

- 跨工作区查全部 NativeIDs，忽略空 ID，区分 ACP 登记项。与普通绑定操作串行复查，竞争时返回已有会话。
- 覆盖旧数据升级、并发、写入失败、重启和删除后再导入。失败不留半条记录，旧消息 ID 和引用快照不变，本地删除不影响来源。

依据[历史会话导入提案](../spec.md)。完成时在本文件记录实现、测试结果与未验证事项。

## 实现说明

- 迁移 23（`internal/store/migrations.go`）只新增表和索引：`imports` 存来源，`import_spans` 存每次导入的消息范围及其在原生历史中的序号，`import_gaps`、`import_summaries` 存缺口和压缩摘要，`history_marks` 存边界。只读沿用 `sessions.read_only`。
- `internal/model/imports.go` 定义相关类型，`Session.Import` 随 `Sessions()` 读出。`HistoryBoundary` 在 store 中按不透明的字符串保存，由工作台转换，store 不依赖 workbench。
- `internal/store/imports.go` 的接口：
  - `FindNative`（08）：查全部工作区、全部 `NativeIDs`，忽略空 ID。`Bound` 是确认同源的会话，`Suspected` 是其他 Agent 下 ID 相同、无法确认的会话。跨入口同源依据 `HistorySource.Store`，aibo 自建会话没有记录 Store，由调用方用 `SameStore` 指明。
  - `ImportSession`（09）：整条会话一个事务，在事务内复查绑定，已有时返回 `*ManagedError` 和会话 ID。疑似重复不阻止导入。`Snapshot` 保存不绑定原生会话的只读快照（11）。
  - `HistoryMark`、`SetHistoryMark`、`AppendHistory`（11）：写入前核对旧边界、当前原生会话和最后一条消息，不符时返回 `ErrHistoryMoved`。
  - `ImportNotes`（10）：导入范围、缺口和摘要。
- `AppendHistory` 接收 `HistoryTail` 的原生序号，由 store 换算成会话内序号。`Updated` 只能改导入来的工具调用，找不到对应消息时返回 `ErrHistoryUnplaced`，整次不写。已被引用覆盖的消息保持原样，在 `Kept` 中列出。
- 写事务先写后查，先取得数据库写锁，两个进程同时导入时也串行。

## 测试结果

测试写在 `internal/store/imports_test.go`，覆盖版本 22 升级与备份、重启、并发导入与补导、逐表写入失败、删除后再导入、快照和引用。测试命令为  `go test ./internal/model ./internal/store` 和 `scripts/check.sh`。

## 没有验证

- 写入失败用触发器模拟，没有测试真实的磁盘写满和进程崩溃。
- 复审已补齐普通绑定时的事务复查和工作台冲突处理，覆盖两种写入顺序和并发竞争。
- 带 `Import` 的只读会话禁止发送，由 09 实现。`FindNative` 也会返回临时旁问会话，08 须决定如何显示。

## Comments

Codex 验收记录。存储迁移、失败回滚、绑定竞争和工作台冲突处理测试通过。 合并快照常规测试和 memprof 通过，缺少 gcc，未运行竞态检测。
