# 37: Codex 的提问（requestUserInput）与 plan 协作模式

**What to build:** Codex 会话能用 Codex 的 plan 协作模式；在这个模式下 Codex 用 `item/tool/requestUserInput` 提问时，aibo 显示问题卡，把回答交回 Codex。

**Status:** needs-triage

**Blocked by:** 35（共用提问的请求类型和问题卡）

背景见 `research/35-ask-user-question.md` 的 “Codex” 一节，探测记录在 `research/35-probes/codex_ask_*.jsonl`。

## 现状

- Codex 只在 plan 协作模式下提供 `request_user_input` 工具（`turn/start` 带 `collaborationMode: {mode: "plan", settings: {model}}`）。默认模式下模型说这个工具不可用。
- aibo 从不设协作模式：`internal/agent/codex` 里的模式是沙箱和审批的预设（Read only、Ask for approval、Approve for me、Full access），没有 plan。所以 aibo 里的 Codex 现在不会提问。
- 请求万一发来，`session.ask` 不认识，服务器回 `-32601 aibo does not support item/tool/requestUserInput`（`internal/agent/codex/codex.go`）。

## 协议（已实测，codex-cli 0.172.0）

- 请求：`item/tool/requestUserInput`（实验性），`threadId`、`turnId`、`itemId`、`isBlocking`、`questions[]{id, header, question, isOther, isSecret, options[]{label, description} | null}`。
- 回答：`{"answers": {"<id>": {"answers": ["..."]}}}`。自己输入的文字直接放进列表，模型能收到。
- 没有多选；`options` 为空是纯文字题；`isOther` 要提供“自己输入”；`isSecret` 要遮挡输入。
- 这个工具调用没有 `item/started`，请求是它在线程通知里唯一的痕迹。
- 开发中的 `default_mode_request_user_input` 开关能让默认模式也提问，这时 `isBlocking: false`，含义没有文档。

## 已定

- 协作模式是模式之外的第二个开关，和模式并列，只有 Codex 显示（ADR 0012，词汇表“协作模式”）。不和 `/permissions` 的预设合成一个列表。
- 切换方式参照模式：在两轮之间改，下一轮的 `turn/start` 带上 `collaborationMode`；可选的预设从 `collaborationMode/list` 读。

## 待定

- plan 结束时 Codex 怎么交出计划、要不要像 Claude Code 的 ExitPlanMode 那样审批（`internal/agent/codex/parse.go` 已在解析 `plan` 条目）。
- 用户拒绝回答时回什么：schema 只有 `answers`，需要探测空回答或 JSON-RPC 错误时 Codex 的表现。

## 步骤

- [x] 定下 plan 协作模式的呈现方式（ADR 0012）
- [ ] 探测：`collaborationMode/list` 的返回；切到 plan 后 Codex 是否报告当前协作模式（`thread/settings/updated` 一类）
- [ ] 探测：拒绝回答（空 `answers` / 错误）、回合中断时 Codex 的表现
- [ ] Codex：支持 plan 协作模式
- [ ] Codex：`item/tool/requestUserInput` 转成 35 的提问请求；回答转回 `answers`；`isSecret` 的输入在界面上遮挡、不写进日志
- [ ] 测试：用 `codex_ask_plan.jsonl` 里的真实请求做解析和回答的测试
- [ ] 用真实的 Codex 实测：plan 模式提问 → 回答 → 模型拿到答案

## Comments
