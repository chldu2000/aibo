# 核对消息边界并增量补导

Status: resolved
Blocked by: 09

## 实施范围

首次导入、补导和工作台完成一轮后记录可核对的原生边界。空闲时支持手动检查，恢复前检查当前绑定。在锁外读取，写入前复查双方版本。

## 验收条件

- 外部追加两轮只追加两轮，再次执行零新增。保留本地标题、消息 ID 和旧引用。只读会话也可手动补导。
- 压缩、分叉、截断、来源丢失或并发变更均不猜测拼接。取消和故障不移动边界。相同原生 ID 的冲突分支只能另存为无续写绑定的只读快照。

依据[历史会话导入提案](../spec.md)。完成时在本文件记录实现、测试结果与未验证事项。

## 实现说明

代码在 `internal/workbench/history_check.go`（读取与比较）和 `history_append.go`（补导、快照、续聊确认、恢复前检查），接入点是 `turns.go` 的 `connect` 和 `events.go` 的轮次结束处理。测试在 `history_check_test.go`，`history_check_export_test.go` 只为测试导出边界。

给 12 的接口（前三个会等待来源，须在后台 goroutine 调用）：

- `CheckHistory(ctx, id)` 返回 `*HistoryCheck`，`Outcome` 有四种：
  - `HistoryCurrent`：无新增。
  - `HistoryAdded`：有新增，`Head`、`Tail`、`Total`、`Updated` 等给出新增范围。`Total` 为 0 时只有标记或工具结果变化。
  - `HistoryConflict`：无法核对，`Err` 是原因，范围字段是整个原生历史，即快照会保存的内容。`Support.Resume` 说明来源是否仍能恢复。
  - `HistoryUnreadable`：读不到来源，`Err` 是原因。
- `CheckHistory` 返回错误表示没有比较：`ErrTurnRunning`、`ErrHistoryRunning`、`agent.ErrHistoryChanging`、`agent.ErrNotLoggedIn`、`ErrHistoryUnbound`（非导入会话或快照）等。这些情况不能用确认绕过，只能稍后重试。
- `AppendHistory(ctx, check)` 补入确认过的新增，返回新消息的范围和因被引用而保持原样的消息。双方任一变化时返回 `ErrHistoryStale`，需重新检查。
- `SnapshotHistory(ctx, check)` 把冲突分支另存为只读快照。每次调用都会新建一份，重复点击由 12 防止。
- `ContinueHistory(check)` 记录用户接受上下文差异，只用于冲突和读不到来源。它不发送消息，只对这一次恢复和看到的那份历史有效，历史再变会重新拦截。
- 恢复前拦截返回 `*HistoryHeldError`，其中的 `Check` 可直接传给上面的方法。它出现在发送的错误、`Status.Error` 和 `PendingMessage.Err` 中。直接发送的消息留在发件箱，处理后调用一次 `RetryPendingAsync`。队列中的消息回到队首并暂停，处理后调用 `ResumeQueue`。取消时什么都不用做。
- `ErrHistoryChoice`、`ErrHistoryUnbound`、`ErrHistoryUnlocated`、`HistoryHeldError` 以及 06 的三个边界错误需由 12 在外壳中措辞，此前显示英文原文。

规则与取舍：

- 只检查导入的会话。拦截点在 `connect`，因此发送、重试、压缩、队列、为读取命令而启动、回退前的连接都经过它。原生会话仍连接时发送不检查，用户可手动检查。
- 成功的轮次结束后在后台重读原生历史并移动边界。aibo 自己的消息按顺序核对：用户消息正文逐条一致，两条用户消息之间的回复拼接后一致，比较时忽略空白。被中断的回复只允许原生记录比 aibo 短（是 aibo 所存内容的前缀）。原生记录更长时按冲突处理，不会静默跳过后半段。确定未送达和已回退的消息不参与。工具调用不参与核对，因为运行时与记录中的写法不同。
- 当时没能移动边界的（尚未写完、下一轮已开始），由后面的轮次或检查补上。所以检查本身可能把边界移过 aibo 已有的消息，但不会移过外部新增的消息，结果为冲突时也不移动。
- 边界之前的工具调用后来才有结果时，边界停在该结果之前，由补导写入。结果夹在 aibo 自己一轮的消息中间时，没有能分开两者的边界，按冲突处理。
- 比较过程不写库。`AppendHistory` 在锁内依次复查取消状态、原生 `Version`、边界和本地标记，全部一致才写入。消息和新标记只由 `store.AppendHistory` 的同一事务写入，过期、取消或写入失败时标记不变。
- `store.AppendHistory` 要求标记已在会话最后一条消息处，所以 aibo 自己的消息仍由 `CheckHistory`、恢复前检查和轮次结束时的比较用 `SetHistoryMark` 移过，不在用户确认补导时进行。
- 原生会话被 aibo 换掉（重置、回退分叉）后，从新原生会话的开头核对。还没有建立边界的新原生会话，恢复时不拦截，与普通会话一致。
- 补导时断开正在运行的原生会话，因为它的上下文里没有新增内容，下一条消息会重新恢复。仍有后台命令时拒绝补导。
- 变化的工具调用若不是导入来的，无法定位，整次不写，并从此按冲突处理。
- 确认冲突后续聊不会重设边界，所以之后每次恢复都会再次询问。
- 按规格，来源不再提供历史读取也算读不到，需确认后才续聊。为此调整了 09 的 `TestImportedSessionContinues`，让它在重启后提供历史。

## 测试结果

验收结果见下方记录。

覆盖：aibo 一轮后外部两轮、重复补导、标题与引用、恢复前拦截与重发、检查中停止、改写、分叉、压缩、截断、来源丢失、快照、续聊确认只对所见历史有效、取消、来源增长、来源运行中、只读补导、迟到的工具结果、重置后的新原生会话。

阻塞问题的回归测试（全部通过）：`TestLateResultWithOwnTurn`、`TestCheckHistoryAfterStopWithMore`、`TestAppendHistoryOfAnotherVersion`、`TestStaleAppendLeavesBoundary`、`TestAppendHistoryCanceledAfterReading`、`TestAppendHistoryNotStored`。给 12 的接口没有变化。

## 没有验证

- 只用假 Agent 编写了测试，没有连接真实的 Claude、Codex 或 ACP。aibo 收到的回复与各来源记录的正文是否一致，需在 13 中核对，不一致时会报冲突。
- Claude 在用户停止一轮后可能写入一条中断提示，它会显示为一条外部新增的用户消息。aibo 发起的 `/compact`、目标自动续跑的轮次也可能无法对上。
- 回退后的核对没有测试。
- 写入失败用 SQLite 触发器模拟，没有测试真实的磁盘错误。
- 中断的回复若在边界移过之后才被来源补写成新条目，会显示为外部新增，可能与本地已有的部分重复。
- 每个成功轮次都会完整重读一次原生历史，没有测量长历史的耗时，也没有验证 ACP 在会话连接期间另开连接加载是否安全。
- 检查通过到原生会话恢复之间仍有很短的间隔，其间的外部写入要到下次检查才会发现。

## Comments

Codex 验收记录。 补导、冲突、取消、迟到结果及中断回复回归测试通过。 常规测试与 memprof 通过，缺少 gcc，竞态检测未运行。
