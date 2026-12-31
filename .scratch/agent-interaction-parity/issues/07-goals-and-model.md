# 07: 跨轮目标与运行时切换模型

Status: ready-for-human

**What to build:** [规格](../spec.md)的 P3「跨轮目标与运行时切换模型」。

- [x] 会话顶部显示目标、状态和可用操作；从会话菜单或 `/goal` 设置
- [x] Codex 对接 `thread/goal/set|get|clear`，可以暂停和继续；Claude Code 走 `/goal`，只能清除
- [x] 一个会话一个目标；待发队列优先，做不到时暂停队列
- [x] 停止时同时请求暂停目标；不能暂停的 Agent 明确说明，并提供清除
- [x] 等待审批、断线和重启后，目标不会自己继续
- [x] Agent 工作时可以换模型：Claude Code 从下一次请求起，Codex 标注「下一轮使用」；失败时保留原来的选择
- [x] 待发消息按开始时的会话设置执行
- [x] 中英文文案、界面测试、数据库升级测试
- [x] 用真实 Claude Code 和 Codex 跑契约测试
- [x] 抓取脱敏的真实协议样本，检查后放进 `testdata`，回填支持的版本

## 实现说明

取舍见 [ADR 0015](../../../docs/adr/0015-goals-are-the-agents.md)。

- `internal/agent/goal.go`：目标的状态、事件（`GoalChanged`、`GoalTurnStarted`）和可选能力（`GoalDeclarer`、`GoalKeeper`、`ModelTimer`）。
- `internal/agent/codex/goal.go`：线程启动后用 `thread/goal/get` 判断是否支持目标，报错就当作不支持。恢复线程前后和断开前，都会暂停进行中的目标；分叉出的线程清除目标。没有请求过的 `turn/started` 视为 Codex 为目标开始的轮次。
- `internal/agent/claude/goal.go`：初始化时列出 `/goal` 才算支持。换模型要等 `set_model` 和 `apply_flag_settings` 都确认，任何一步失败都换回原来的模型。
- `internal/workbench/goal.go`、`goal_ops.go`：目标与队列、停止的协调，以及用户的操作。
- `internal/workbench/models.go`：先问 Agent，确认后才保存。更换期间队列等待。
- `internal/shell/goal.go`：顶部的目标栏和填写框。
- 第 22 个迁移：会话的目标。

## 契约测试

会使用已登录的账号，两个 Agent 合计约 30 个很短的轮次。目标只要求回复单词，在临时目录里进行，Agent 请求的操作一律不允许；换模型的测试只允许一条等待几秒的命令。目标超过 12 轮或 4 分钟，测试会停止会话并断开 Agent。

```powershell
$env:AIBO_CONTRACT = "1"
$env:AIBO_CONTRACT_CAPTURE = "$PWD\build\goal"   # 可选，必须是绝对路径
go test ./internal/contract -run 'ContractGoal|ContractModelWhile' -v -timeout 45m
```

| 测试 | 要证明的事 |
| --- | --- |
| `TestContractGoalWireClaude` | 不经过 aibo 的适配器：`/goal` 达成、中断、清除时的输出，目标事件的字段，一个目标有几个 `result` |
| `TestContractGoalWireCodex` | 不经过适配器：目标的设置、暂停、继续、清除，自动开始的轮次怎样通知，目标进行中 `thread/settings/update` 是否可用 |
| `TestContractGoalRecordClaude` | 诊断：目标的状态出现在哪里。分别看输出和 hook 事件的字段、单独的 `/goal` 的原话、会话记录里的 `goal_status`。只设两个目标，最多六次和两次回复后中断 |
| `TestContractGoalReached` | 目标达成后不再继续；期间排队的消息单独成为一轮；可以关闭目标 |
| `TestContractGoalStopAndRestart` | 停止和重启后都不会自己继续；Codex 可以继续，并给队列让位；清除后的消息正常回答 |
| `TestContractModelWhileRunning` | 工具运行时换模型。Claude Code 看之后回复里的 `message.model`，Codex 看下一轮上报的模型；不存在的模型不改变原选择 |

目标没有被接受时（版本不支持，或目录未受信任），测试会跳过并写出 Agent 的原话。抓取规则与 [06](06-rollback.md) 相同，目标内容和检查原因不写进样本。

## 真实 Agent 验收

2026-12-31 第一次运行，Windows，Claude Code 2.1.358、codex-cli 0.180.0：

| 测试 | Claude Code | Codex |
| --- | --- | --- |
| `TestContractGoalWire*` | 通过 | 通过 |
| `TestContractGoalReached` | 失败：一直是「状态未知」 | 失败：超过 12 轮 |
| `TestContractGoalStopAndRestart` | 通过 | 失败：排队的消息被拒绝，`the Agent is busy` |
| `TestContractModelWhileRunning` | 通过 | 通过 |

同日修复后在上述版本重新运行，表内全部通过，TestContractGoalRecordClaude 也通过。12 份脱敏样本保存在 internal/contract/testdata/goals。以下记录首次失败的原因和修复措施。

- **Claude Code 不在输出里说目标的状态。** 达成、中断、清除时都没有目标事件。状态只写进会话记录 `<配置目录>/projects/*/<会话 ID>.jsonl`，是类型为 `goal_status` 的附件：设置时 `met:false, sentinel:true`，达成时 `met:true` 并带 `iterations` 和 `reason`，清除时 `met:true, sentinel:true`。适配器现在在目标的轮次结束后读这一条（`goal_record.go`）。最多等 2 秒，读不到仍显示「状态未知」。
- **Codex 的提示写了「不用任何工具」**，而它的模型要靠工具标记目标完成，所以一直继续。这是测试的问题，提示已改。
- **Codex 说了「已暂停」之后，仍会开始一个先前排好的轮次。** 工作台以为会话空闲，发出了排队的消息。现在目标在两轮之间暂停时，先等这一轮；2 秒内没有开始，才算空闲。

已确认：

- Claude Code 的一个目标只有一个 `result`。达成的目标只检查过一次；检查多次的情况由 `TestContractGoalRecordClaude` 验证。
- Codex 设置目标后立即开始轮次，发出 `turn/started`。目标进行中可以用 `thread/settings/update`。
- `set_model` 在轮次中途从下一次请求起生效，不存在的模型会被拒绝；Codex 从下一轮起生效。

复测中，Claude Code 第一次检查未通过时写入 met:false 且没有 sentinel，第二次检查通过时写入 met:true 和 iterations:2。单独查询 /goal 可以识别仍然活动的目标，但达成和清除都返回 No goal set。开启钩子事件也没有提供等效的达成证据。
界面经过自动测试，未人工目测。

## 已知限制

- Claude Code 的目标不能暂停。中断后，下一条消息里可能会接着做，界面有提示。清除目标要占用一个轮次，所以只能在空闲时进行。
- 目标进行中更改模式或撤销规则，要等目标暂停或结束、重新连接后才生效。
- Claude Code 的会话记录不是公开接口，格式可能随版本变化；读不懂时显示「状态未知」。
- Codex 暂停前后自己刚好开始一轮，那一轮会先做完，待发消息排在它后面。如果它在暂停 2 秒之后才开始，待发消息仍可能被拒绝。
- Claude Code 分叉出的原生会话可能自带原会话的目标，aibo 不显示也不清除它。
- 正在连接 Agent 时不能换模型。ACP Agent 没有目标，也只能在空闲时换模型。
- 旁问没有目标。
