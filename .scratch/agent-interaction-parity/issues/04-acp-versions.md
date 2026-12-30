# 04: ACP v1/v2 双版本协商与运行中追加消息

Status: ready-for-human

**What to build:** [规格](../spec.md)的 P0.4。

- [x] 每个 ACP 实例单独设置协议：`v1`（默认）、`v2`、`auto`
- [x] 自动模式先请求 v2，只有明确的版本不匹配才改用 v1 重连，至多一次
- [x] 设置页可以选择协议，卡片显示上次协商到的版本，以及它来自探测还是会话
- [x] 无共同版本时说明双方版本和可用的设置
- [x] v2 的会话、轮次、工具、审批、提问、设置和停止
- [x] v2 工作中可以「追加消息」，与「插话」分开标注
- [x] 中英文文案
- [x] 模拟 Agent 按真实报文跑完整的 stdio 往返
- [ ] 用本机 OpenCode、Cursor 跑回退契约测试
- [ ] 用真实的 v2 Agent 验收

## 实现说明

- `internal/agent/acp/negotiate.go`：每个连接各自协商。v2 请求得到 v1 的回答，或 `-32602` 指明是 v1 才有的 `clientCapabilities`、`clientInfo` 字段，才算版本不匹配。登录失败、超时、进程退出和说不清的错误都不降级。回退前关掉第一个进程，这时还没有建立会话，也没有发过消息。
- `internal/agent/acp/v2.go`：v2 的 `session/prompt` 响应只表示接收。Agent 每次从工作到空闲算一段，提示词归到它的 `user_message` 回显或响应所在的那一段，这一段结束，轮次才结束。归不到任何一段的记为结果未知。
- 追加的消息按发送顺序得出结果：加入当前工作、另起一轮、没有接收或未知。每条提示词用新的 `idempotencyKey`，aibo 不自动重发。
- `internal/workbench/steer.go`：追加复用插话的持久化和对账流程。没有归属证据时，消息记为「追加消息」，不写进某个轮次；重试也不重发它。
- `internal/agents/protocol.go`：`agents.json` 的 `protocol` 字段。没有这个字段的旧配置按 v1 运行，文件不改写。修改后换用新的适配器，旧的探测结果随之作废；空闲会话断开，工作中的会话在本轮结束后重连。

## 契约测试

不发送提示词，只握手、建立会话和读取列表。测试先确认只用 v2 时得到版本错误，再确认默认和自动设置都以 v1 启动。OpenCode 使用临时数据目录，Cursor 使用临时设置目录并要求已登录。Agent 若已支持 v2，测试会跳过并说明。

```powershell
$env:AIBO_CONTRACT = "1"
go test ./internal/contract -run ContractACPFallback -count=1 -v -timeout 20m
```

2026-12-31 实测通过。OpenCode 2.4.2 与 Cursor CLI 2026.11.22 均在仅 v2 时报告版本 1，自动回退和显式 v1 均成功启动。自动回退后分别读到 10 个模型、2 种模式和 60 个模型、3 种模式。

## 已知限制

- 没有真实 v2 Agent 的抓取数据，v2 的行为只由按官方文档写的模拟 Agent 验证。
- 没有用户消息时 Agent 自己开始的工作会显示内容，会话不显示为工作中。
- 一段工作结束后才到的内容修改会丢弃。
- 轮次结束时仍未答复的审批会取消，包括后台工作的审批。
- Markdown 计划显示为回复。`plan_removed`、通知、会话消息和子 Agent 的内容不显示。
- 布尔类型的设置项不显示。清空用量的更新不反映在界面上。
- 追加只支持文字，图片只能排队。
