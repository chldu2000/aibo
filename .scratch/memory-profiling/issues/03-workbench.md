# 03: 工作台业务内存指标

**What to build:** 开发者可将内存变化与已加载的会话历史、消息规模和活跃 Agent 数关联。

**Blocked by:** 01 Go Runtime 内存采样

**Status:** ready-for-agent

- [x] 同一采样点记录已加载会话数、其中的消息总数、消息内容字节数和活跃 Agent 数。说明内容字段、计数与去重规则。
- [x] 仅统计内存中已加载的数据，不触发历史读取或全量克隆，不在工作台锁内遍历全部消息或写盘。
- [x] 采样文件仅含聚合值，不含会话正文、提示词、工具输出原文或凭据。内容字节数与实际堆大小分开解释。
- [x] 用假 Agent 验证历史加载、重复切换、流式更新、任务结束及并发采样，提供复现步骤。

## 实现说明

- `internal/workbench/memory.go` 新增：
  - `Workbench.MemoryStats()`：已加载的会话数、消息数、内容字节数、活跃 Agent 数（有原生会话的会话）、正在回复的会话数；
  - `Workbench.Showing(id)`：08 的场景用它判断会话是否已经显示。
- 只有开启采样时才跟踪内容大小（验收修正）：
  - `workbench.Options.TrackMemory` 在打开工作台时定下，存为 `w.trackMemory`，之后不再改变。`cmd/aibo` 设为 `a.prof != nil`，也就是设置了 `AIBO_MEMPROF_DIR` 并成功启动了采样。
  - 没有开启时，`w.measure` 和 `w.measureAll` 直接返回：不为消息分配 `sizes`，也不递归计算子消息。
  - 这时 `MemoryStats.ContentBytes` 为 0、`ContentTracked` 为 false，探针把 `wb_content_bytes` 留空，不写 0。其他计数本来就没有逐消息的开销，照常给出。
- 开启时，每个会话保存每条消息的内容大小（`sizes`）和它们的和（`content`）。内容大小只在消息变化的地方重新计算：
  - 加载历史时（`load`）；
  - 追加消息时（`item` 和 `turns.go` 的用户消息）；
  - 事件处理末尾对本次改过的消息（`handle` 的 touched 循环，所有正文、思考、工具输入输出和子 Agent 消息的改动都走这里）。

  采样时持锁只遍历会话，不遍历消息，不读数据库，不克隆，不写盘。加载历史时会在锁内把刚读出的消息计算一遍，这是加载本身已经持锁的那一步，不是采样的开销。
- 内容字段：正文、思考、工具调用的输入和输出，递归包括子 Agent 消息。不含原始事件、审批、计划结构和附件。计数规则：每个会话按 ID 只算一次；消息只算顶层；删除的会话随即不计。
- `cmd/aibo/memprof.go` 的 `workbenchProbe` 把这些值写成 `wb_*` 列。工作台打开前或关闭后这些列留空。采样文件里只有聚合值。
- 测试：
  - `internal/workbench/memory_test.go` 的 `TestMemoryStats` 用假 Agent，每一步都与从 `Messages()` 重新计数的结果比对：新建、流式回复加思考、工具输入输出、子 Agent、计划、整段替换、重开后历史加载、两个会话反复切换、窗口显示、删除会话。
  - `TestMemoryStatsWhileStreaming`：4 个 goroutine 在 200 段流式输出期间并发采样，内容字节只增不减，最终等于 2002。
  - `TestMemoryStatsUntracked`：用普通选项打开的工作台，经过一轮带工具调用和子 Agent 的回复，再重开加载历史。检查会话里没有保存任何大小（`export_test.go` 的 `MeasuredSizes` 读 `cap(sizes)` 和 `content`），内容字节为 0 且未标记为已跟踪，其他计数照常。上面两个测试改用 `TrackMemory: true` 打开。
  - `internal/shell/memprof_showing_test.go`：真实的外壳渲染以后 `Showing` 成立。
  - `cmd/aibo-memprof/seed_test.go`：固定数据打开后统计正确。

  复现步骤：`go test ./internal/workbench -run MemoryStats -v`。
- 说明：`docs/memory-profiling.md` 的“工作台”一节，包括内容字节与实际堆大小的区别。

### 验收记录（2026-12-13）

工作台竞态检测通过。两轮结束时均计入 3602 条消息，包括固定数据和流式对话。关闭采样时跳过逐消息统计。
