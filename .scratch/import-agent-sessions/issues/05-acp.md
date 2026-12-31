# 隔离读取 ACP 会话回放

Status: resolved
Blocked by: 01

## 实施范围

按登记项探测 session/list 和 loadSession。独立连接执行 session/load，仅收集目标会话响应前的回放，合并分块，关联工具结果，失败丢弃并关闭连接。

## 验收条件

- 用 OpenCode 和 Cursor 录制样本验证非空回放、工具成功与失败、跨会话事件、超时和权限请求。正常恢复仍抑制旧消息。
- 不调用 session/new 探测历史。验证加载前后内容、列表和配置，未知实现不能保证只读时禁用并解释。仅能加载时支持手填 ID。

依据[历史会话导入提案](../spec.md)。完成时在本文件记录实现、测试结果与未验证事项。

## Comments

### 实现（2026-12-31）

适配器位于 `internal/agent/acp`，`internal/agents` 负责校验内置登记身份。

- `history.go`：`acp.Agent` 实现 `agent.HistoryProvider`。每次探测、列举、读取各用一个独立进程，返回前结束。只发 `initialize`、`session/list`、`session/load`，`mcpServers` 为空，不调用 `session/new`，不改设置。
- 读取顺序：在当前工作区的列表里找到目标 ID 并核对目录，再 `session/load`，再查一次列表。标题、目录或更新时间变了就报 `ErrHistoryChanging`。全部读完、校验通过、进程结束之后才分批交出，失败时调用方一条也收不到。
- 只收目标会话在请求与成功响应之间的更新。Agent 提出的任何请求（权限、表单、文件、终端）都拒绝，并以 `ErrHistoryUnsafe` 结束。Agent 停止发送超过启动时限（默认 45 秒，Cursor 90 秒）按中断处理，整次读取上限 30 分钟。错误不带 Agent 的原话。
- `history_replay.go`：合并分块，按 `toolCallId` 关联调用与结果，分条规则与正常对话一致。附件只留名称和类型。认不出的内容标为缺口。版本是还原后全部内容的摘要。
- `updates.go` 只把工具输出的提取抽成函数，与正常对话共用。`transport.go` 在读取历史的连接上改走单独的分支，正常恢复的路径不变。

**只读名单**。ACP 不保证 `session/load` 无副作用，所以按登记身份、程序和版本放行（见复审修正），目前只有[第二轮验证](../spec.md#第二轮验证)测过的 OpenCode 2.4.2 和 Cursor 2026.11.22-e9042b2。其他程序和版本返回 `ReadUnsafe`，仍可列举，不能读取。Cursor 握手时不报名称和版本，靠 `cursor_login` 和安装目录名识别，因此 macOS、Linux 上的 Cursor 目前一律不放行。

**手填 ID**。有列表时在列表里核对。没有列表时，协议不告诉会话属于哪个目录，只有已验证会拒绝其他目录会话的程序才放行（`replayer.confined`），目前没有这样的程序。

### 测试

- `history_test.go`：Cursor 2026.11.22 与 OpenCode 1.19.6 的回放样本（含工具成功与失败）、跨会话和响应后的更新、各类请求、超时、取消、进程退出、未登录、目录不符、翻页、仅能加载、恢复时仍不显示旧消息。
- `testdata/opencode-1.19.6-load.jsonl` 摘自 `.scratch/agent-extensibility/research/01-probes/restart.jsonl`，删去一轮对话、三段思考和设置，并截短了一段工具输出。
- `history_contract_test.go`：`AIBO_CONTRACT=1` 时用真实会话对比两次加载的内容、列表和设置。新版本通过后再加入名单。

### 复审修正（2026-12-31）

- **放行绑定登记身份**。原先只看握手自报的名称和版本，自定义登记可以冒充。现在还要求登记项担保（`acp.Agent.SetHistoryProgram`），默认不担保，报告 `ReadUnsafe`。`internal/agents` 只在检测后担保内置的 OpenCode 和 Cursor，条件是命令名是它自己的、版本检查通过、启动参数未改。自定义登记即使指向同一个程序也不放行。担保随进程启动时的命令固定，换命令即失效。
- **回放从真正写出 `session/load` 时开始**。此前从排队等待写入时就开始收。现在写出之前若收到目标会话的对话内容，按 `ErrHistoryChanging` 结束且不再发送加载请求。标题、设置、命令等状态更新忽略。
- 新增 `internal/agent/acp/history_guard_test.go` 和 `internal/agents/history_test.go`。假 CLI（`testdata/fakecli`）增加 OpenCode 与 ACP 握手。

剩余限制：身份按文件名和版本检查判断，没有核对签名或摘要，用户把别的程序命名为 `opencode` 仍会被当作内置程序。Agent 在收到加载请求前一刻发出、写出之后才被读到的更新，协议上无法与回放区分。

### 未验证

- Cursor 的新适配器尚未在登录环境复测。
- 没有 OpenCode 2.4.2 的回放样本，格式按 1.19.6 的样本和 2.4.2 的实时记录处理。
- 列表游标能否跨进程使用。
- 列表是否混入子 Agent 会话：ACP 没有字段可以区分。
- ACP v2 的历史读取，目前报告为不支持。
- 加载时，Agent 自己配置的 MCP 服务器或插件是否会启动。

Codex 验收记录。ACP 与登记测试通过，OpenCode 2.4.2 隔离契约复读两次均返回四条。 合并快照常规测试和 memprof 通过，缺少 gcc，未运行竞态检测。
