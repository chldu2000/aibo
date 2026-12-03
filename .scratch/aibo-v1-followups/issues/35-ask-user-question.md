# 35: 展示并回答 Agent 的提问（AskUserQuestion）

**What to build:** Agent 向用户提问时（Claude Code 的 AskUserQuestion），aibo 把问题和选项显示成可选的列表。用户选好或填写后，答案交回 Agent。

**Status:** ready-for-agent

现状：aibo 没有专门处理这类提问，只把它当成一个普通工具的审批请求。

1. Claude Code 发来 `can_use_tool` 请求，`tool_name` 是 `AskUserQuestion`。`approval()`（`internal/agent/claude/approval.go`）的 switch 没有单独处理它，走进 `default` 分支，标成 `agent.ActionTool`。
2. 外壳显示通用审批卡“使用工具 AskUserQuestion”，问题和选项只是 `pretty(a.Input)` 格式化出来的原始 JSON（`internal/shell/approval.go`，超过 200 行截断）。
3. 卡片只有允许一次 / 本会话允许 / 拒绝 / 拒绝并停止，用户选不了选项，也填不了答案。
4. 选“允许”时，`response()` 把原输入原样作为 `updatedInput` 发回去，里面没有答案。已实测：Claude 收到的工具结果是 “The user did not answer the questions.”。

Codex：`internal/agent/codex/approval.go` 只接了 MCP 的 `mcpServer/elicitation/request`，同样按审批处理，没有问答界面。Codex 和 ACP 自己的提问机制见下文。

## 协议（已探测，见 `research/35-ask-user-question.md`）

- 请求：`can_use_tool`，`tool_name: AskUserQuestion`，`input.questions[]` 每项有 `question`、`header`、`multiSelect`、`options[]{label, description}`；另带 `requires_user_interaction: true`，没有 `permission_suggestions`。
- 回答：`behavior: allow`，`updatedInput` = 原输入 + `answers`，`answers` 是“问题文字 → 字符串”的对象。多选用 `", "` 拼接标签，Claude 原样收到。
- 自己输入的回答：值直接填用户打的字，也可以和标签混在一起（如 `"Cat, a parrot named Kiwi"`）。已实测：Claude Code 会认出这不是选项，换一种措辞告诉 Claude 仔细读用户的回答。
- 不回答：`deny` 加一句说明即可，说明原样成为工具结果，回合继续。
- 模式：`default`、`auto`、`bypassPermissions` 都会发来请求；`dontAsk` 下 Claude Code 自己拒绝，不发给 aibo，Claude 会知道被拒，aibo 不用处理。

## 已定（2026-12-03）

- 用户不想回答时用现有的“拒绝”（`deny`），不另加“跳过”。
- 每个问题都提供“自己输入”：选它后出现文本框，提交时用输入的文字作为这个问题的答案；多选题里可以同时勾选项和填文字，按 `", "` 拼在一起。

## Codex 和 ACP（已调查，见研究记录同名章节）

- **Codex**：有专门的服务端请求 `item/tool/requestUserInput`（实验性）。问题按 `id` 区分，带 `options`（可以为空，表示纯文字题）、`isOther`（允许自己输入）、`isSecret`（输入要遮挡）；没有多选；回答是 `answers{id: {answers: [...]}}`。已实测：只在 plan 协作模式（`turn/start` 带 `collaborationMode: plan`）下提供这个工具。aibo 从不设协作模式，所以现在的 Codex 会话里根本不会提问；万一请求发来，aibo 会回 `-32601`。
- **ACP**：规范在 2026-07-24 把 `elicitation/create` 定为稳定版。form 模式用一份受限的 JSON Schema 描述要填的内容，回答是 `accept` + `content`，或 `decline` / `cancel`。客户端要在 `initialize` 里声明 `clientCapabilities.elicitation.form` 才会收到；aibo 现在没有声明。
  - opencode 2.4.2：从安装包里的代码读到，它的 question 工具会通过 `elicitation/create` 提问。单选是 `oneOf`，多选是 `array` + `anyOf`；允许自己输入时多一个 `<key>_custom` 字符串属性。客户端没声明能力时，它会取消提问，并告诉模型“这个客户端显示不了问题，自己做合理假设”，不会卡住。本机 opencode 免费额度用完，没能实测。
  - Cursor：有扩展方法 `cursor/ask_question`，但据论坛报告，`agent acp` 目前从不提供 AskQuestion 工具（官方已确认，尚未修复）。暂时无事可做。

结论：三家的提问能套进同一个模型。每个问题有键、标题、问题文字、选项（值、标签、说明）、是否多选、是否允许自己输入、是否遮挡；回答是每个问题的若干个字符串。ACP 还能问数字、布尔值和带约束的文字，Codex 的 MCP elicitation（`mcpServer/elicitation/request`）也带 `requestedSchema`，它们可以共用一个 JSON Schema 表单。

## 范围（2026-12-03 定）

本工单只做 Claude Code，但请求类型按三家通用的形状设计。ACP 的表单提问（顺带 Codex 的 MCP elicitation）见 36；Codex 的 `requestUserInput` 和 plan 协作模式见 37。

## 请求类型（推荐设计，实现前可再议）

提问是审批请求的一种，不另起事件。这样待答、已答、持久化、离开会话时的处理（参照 32）、“拒绝”都沿用审批的现有机制。

- `GLOSSARY.md` 加一条 **提问 (Question)**：Agent 在回合中向用户要答案的审批请求；用户选择选项或自己输入作答，也可以拒绝回答。
- `agent.ApprovalRequested`：新增 `Action = ActionQuestion` 和 `Questions []Question`。`Question`：`Key`（Claude 用问题文字，Codex 用 `id`，ACP 用属性名）、`Header`、`Text`、`Options []QuestionOption{Value, Label, Description}`、`Multi`、`Other`（允许自己输入）、`Secret`。Claude 的问题 `Other` 恒为 true。
- 回答：新增可选接口 `agent.QuestionAnswerer`，`RespondQuestion(ctx, id string, answers map[string][]string) error`，键是 `Question.Key`，值是选中的标签和自己输入的文字。拒绝仍走 `RespondApproval` 的 deny 选项。
- 问题卡的选项只有“提交”和“拒绝”：Claude 的提问不给“允许一次 / 本会话允许 / 拒绝并停止”。

## 大致步骤

- [x] 探测：真实 Claude Code 发起 AskUserQuestion，记录 `can_use_tool` 的输入，并试出能被接受的答案格式
- [x] 探测：其他模式下是否仍然发来请求；自己输入的回答是否被接受
- [x] 调查：Codex（`requestUserInput`）和 ACP（`elicitation/create`；opencode、Cursor）的对应机制
- [ ] `GLOSSARY.md`：加“提问”
- [ ] `internal/agent`：`ActionQuestion`、`Question`、`QuestionOption`、`QuestionAnswerer`（见上文）
- [ ] `internal/agent/claude`：识别 `AskUserQuestion`，解析 `questions`；`RespondQuestion` 把答案按问题文字写进 `updatedInput.answers`，多个用 `", "` 拼接；拒绝回 `deny` 加说明
- [ ] 工作台：转发 `RespondQuestion`，Agent 不支持时报错；提问的记录和已答状态沿用审批
- [ ] 外壳：渲染问题卡，支持单选、多选，以及“其他”自由输入；提交后卡片收起（参照 32 的已答审批处理）
- [ ] i18n：卡片文字进 locales
- [ ] 测试：claude 包的请求解析和回复（testdata 用探测到的真实 JSONL），外壳的选择和提交
- [ ] 用真实的 Claude Code 实测：提问 → 选择 → Agent 拿到答案继续执行

## Comments
