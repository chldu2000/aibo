# 36: ACP Agent 的表单提问（elicitation/create）

**What to build:** aibo 声明支持 ACP 的 form 模式 elicitation。ACP Agent 用 `elicitation/create` 向用户要信息时（如 opencode 的 question 工具），aibo 按请求里的 JSON Schema 显示表单，用户填好后把内容交回 Agent。Codex 的 MCP elicitation 改用同一个表单。

**Status:** ready-for-agent

**Blocked by:** 35（共用提问的请求类型和问题卡）

背景见 `research/35-ask-user-question.md` 的 “ACP” 和 “One model for all three” 两节。

## 现状

- aibo 的 `initialize`（`internal/agent/acp/acp.go`）没有声明 `clientCapabilities.elicitation`。
- `session.incoming`（`internal/agent/acp/transport.go`）只处理 `session/request_permission`，别的请求一律回 `-32601`。
- opencode 2.4.2 因此不发提问：它取消表单，并告诉模型“这个客户端显示不了问题，自己做合理假设”。用户看不到问题。
- Codex 的 `mcpServer/elicitation/request`（`internal/agent/codex/approval.go`）只显示成审批卡：允许 / 拒绝 / 停止，回 `{action}`，从不带 `content`。如果 MCP 服务器要的是表单，它拿不到任何内容。

## 协议

- 请求：`elicitation/create`，`mode: "form"`，`message`，`requestedSchema`（扁平的 object：`properties`、`required`），作用域是 `sessionId`（可带 `toolCallId`）或 `requestId`（会话之外）。
- 回答：`{"action": "accept", "content": {...}}`，或 `{"action": "decline"}`，或 `{"action": "cancel"}`。
- 能力：`initialize` 的 `clientCapabilities.elicitation.form` 不为空（`{}` 即可）。只声明 `form`，不声明 `url`：URL 模式（OAuth 一类）不在本工单内。Agent 请求没声明的模式时，按规范回 `-32602`。
- Codex 的 `mcpServer/elicitation/request` 的参数和回答与此相同（`mode`、`message`、`requestedSchema`；回答 `action` + `content`），schema 用 `codex app-server generate-json-schema` 可以生成。

## 属性 → 控件

| Schema | 控件 |
|---|---|
| `string` + `oneOf[{const, title, description}]` 或 `enum` | 单选 |
| `array`，`items` 为 `anyOf[{const, title, description}]` 或 `enum` | 多选（`minItems`、`maxItems`） |
| `string`（`format`、`minLength`、`maxLength`、`pattern`） | 文本框 |
| `number`、`integer`（`minimum`、`maximum`） | 数字框 |
| `boolean` | 开关 |

- `default` 预先填好；`required` 的字段不填不能提交；`title`、`description` 作为标签和说明。
- opencode 的约定：允许自己输入的字段会多一个 `<key>_custom` 字符串属性（标题 “<标题> (other)”）。紧跟在一个选择题后面、名字是 `<key>_custom` 的属性，合并成那道题的“自己输入”，和 35 的问题卡一致；其他情况按普通文本框显示。
- 不认识的属性类型：整份表单显示不了时，回 `decline`，并记一条 warn 日志（字段形状用 `agent.Shape`）。

## 已定

- 用户点“拒绝”回 `decline`（和 35 一样复用现有的拒绝）；回合被中断或会话关闭时，还没回答的表单回 `cancel`。
- `requestId` 作用域（会话之外）的请求：aibo 没有地方显示，回 `decline`。

## 步骤

- [x] `initialize` 声明 `elicitation.form`
- [x] 对照 OpenCode 声明表单能力前后的 initialize 响应
- [x] 对照 Cursor 声明表单能力前后的 initialize 响应
- [x] ACP：处理 `elicitation/create`，转成 35 定下的提问请求（问题模型按上表扩展数字、布尔、文本约束），回答转回 `content`
- [x] 外壳：问题卡支持上表的控件和校验
- [x] Codex：`mcpServer/elicitation/request` 有 `requestedSchema` 时用同一个表单，回 `accept` + `content`；没有 schema 时保持现在的审批卡
- [x] 测试：ACP 包用 opencode 形状的请求（`research/35-ask-user-question.md` 里的 schema 映射）做解析和回答的测试；外壳测试各控件和必填校验
- [ ] 用真实的 opencode 实测：question 工具 → 表单 → 回答 → 模型拿到答案（本机 opencode 免费额度用完，需要可用的模型提供方）

## Comments

- ACP 和 Codex MCP 的表单复用问题卡、拒绝选项和 `RespondQuestion`。属性按请求里的顺序显示，相邻的 OpenCode `<key>_custom` 字段合并进选择题，提交时仍用独立的属性名。工作台只保存公开答案，所有答案都是保密值时也会记下已提交状态。
- OpenCode 2.4.2 的两次真实握手响应相同。握手 JSONL 和无模型调用的契约测试已加入 ACP 包。表单请求测试用的是按已有探测结果构造的 JSONL。Codex 请求和响应已对照 0.172.0 生成的协议定义，并通过适配器测试。MyGO Tester 遍历各控件和必填校验，假 Agent 测试重开数据库后的已答状态。
- 未验证 OpenCode 的真实提问回合，本机免费额度已经用完。Cursor 在沙箱内初始化前就因 `uv_os_get_passwd returned ENOMEM` 退出。Codex MCP 表单未用真实服务器跑端到端回合。
- Windows 沙箱无法写默认 Staticcheck 缓存。将 `STATICCHECK_CACHE` 指向可写的临时目录后，`scripts/check.sh` 的普通测试只失败于已知的 `TestCancelProbeTree`（`probe child still running: wait = 258`）。加上 `GOFLAGS=-skip=^TestCancelProbeTree$` 后，带竞态工具链的完整检查通过。

验收（Claude，2026-12-04）：看过 diff。共用的 schema 解析和校验放在 `internal/agent`（`ElicitationQuestions`、`QuestionContent`），ACP 和 Codex 都用它；中断、关闭、回合结束时未答的表单回 `cancel`；保密问题的回答不进数据库（`QuestionAnswered` 记下已提交）。Codex 的 `ask` 里“本会话已允许”的回复从 `go send` 改成了同步发送，和同一读循环里回 `-32601` 的做法一致。在本机完整跑 `scripts/check.sh`（含 `-race`）通过；35 的 `TestContractAskUserQuestion` 用真实 Claude Code 重跑仍然通过。Cursor 2026.11.22 在本机（沙箱外）声明表单能力前后的 initialize 响应逐字节相同，它没有提供提问工具，和工单里的判断一致。
仍未验证：opencode 的真实提问回合（额度用完）、Codex MCP 表单的真实端到端回合、实机看表单的样子。
