# 03: Codex、Claude Code 原生插话

Status: ready-for-human

**What to build:** [规格](../spec.md)的 P0.3。

- [x] Codex 用 `turn/steer`，带 `expectedTurnId`
- [x] Claude Code 用 stream-json 的 `priority: "next"`，靠 `--replay-user-messages` 的回显确认
- [x] 确认后才记录消息，归到它实际所在的轮次
- [x] 轮次交界：Claude Code 结束后才接收的，记为下一轮的起始消息，并等这一轮结束
- [x] Ctrl+Enter（macOS 为 ⌘+Enter）插话，设置里可以和 Enter 互换
- [x] 待发项「改为插话」，失败后重试或转为排队
- [x] 中英文文案
- [ ] 用真实 Agent 跑契约测试，把抓取数据放进 `testdata`

## 实现说明

- `internal/agent/turns.go`：可选能力 `Steerer`，事件 `TurnStarted`、`SteerFailed`。`Steer` 返回 nil 只表示已递交，结果由随后的事件说明。
- `internal/agent/claude/steer.go`：aibo 写的每条用户消息带一个 uuid，按回显的 uuid 对应。`result` 到达时还有插话没有回显，会话仍算忙，等它开始下一轮。停止时先用 `cancel_async_message` 撤回，再中断；撤不回而又开始的轮次，再中断一次。Claude Code 因此也声明了“接收确认”。
- `internal/agent/codex/turns.go`：目标轮次过期、审查、停止中都不递交。Codex 明确拒绝算没有送达，答非所问算结果未知。
- `internal/workbench/steer.go`：插话先作为「正在发送」写进队列（第 19 个迁移给 `queue` 加 `state`），确认后在同一个事务里记录并离开队列。这期间队列不前进，也不能开始别的轮次。
- 结果未知时队列暂停，不自动重发。迟到的确认仍然有效。重启时还在路上的记为结果未知。
- 轮次结束后 30 秒仍没有结果，断开原生会话并记为结果未知，免得会话一直占着。
- 重试只重发这一轮的起始消息，不重发插话。需要重新登录时，横幅写明会重发哪一条。
- 按键和按钮只做界面上已经显示的动作。到时已经不能插话的，草稿留在输入框里并说明原因。
- 等待审批或回答、启动、压缩、停止中，以及 Agent 自带命令的轮次，只能排队。

## 契约测试

会使用已登录的账号，约二十个很短的轮次。每个会话用单独的临时目录，只批准等待几秒的那一条命令。

```powershell
$env:AIBO_CONTRACT = "1"
$env:AIBO_CONTRACT_CAPTURE = "$PWD\build\steer"   # 可选，必须是绝对路径
go test ./internal/contract -run ContractSteer -v -timeout 30m
go test ./internal/agent/codex -run ContractSteerStale -v
```

只跑一个 Agent：`-run 'ContractSteer.*/claude'` 或 `/codex`。抓取文件只保留白名单里的字段，编号会替换，正文只留测试用词；放进 `testdata` 前仍要看一遍。

| 测试 | 要证明的事 |
| --- | --- |
| `TestContractSteerWhileAToolRuns` | 工具运行中插话，消息和回复都在同一轮 |
| `TestContractSteerAsTheTurnEnds` | 交界处加入本轮、开始下一轮或没有送达，三种都归属正确。实际走到哪一种看时机，日志会写明 |
| `TestContractSteerThenStop` | 停止后不会自己继续，消息有明确结果 |
| `TestContractSteerStaleTurn` | Codex 拒绝过期的 `expectedTurnId` |

## 真实协议验收

2026-12-31，Claude Code 2.1.358 与 Codex CLI 0.180.0 的工具运行中插话、轮次交界、插话后停止测试均通过。Codex 还通过过期轮次拒绝测试。脱敏样本位于internal/contract/testdata/steer/TestContractSteer*.jsonl。

Claude 在交界处先返回原轮次 result，随后以同一 UUID 回显 PELICAN 并开始下一轮。Codex 在此次交界测试中将三条插话分别加入各自的当前轮。停止测试中 Claude 撤回了待收消息，Codex 已接收消息。其他时序仍由模拟测试覆盖。界面经过自动测试，未人工目测。

## 已知限制

- 图片只能排队，等契约测试覆盖后再开放。
- 引用来自本轮还不能读取的工作区时，不能插话。
- 审查、压缩等轮次不能插话。
