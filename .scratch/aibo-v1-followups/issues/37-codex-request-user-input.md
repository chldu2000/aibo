# 37: Codex 的提问（requestUserInput）与 plan 协作模式

**What to build:** Codex 会话能用 Codex 的 plan 协作模式；在这个模式下 Codex 用 `item/tool/requestUserInput` 提问时，aibo 显示问题卡，把回答交回 Codex。

**Status:** ready-for-agent

**Blocked by:** 35（共用提问的请求类型和问题卡）（已完成）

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
- plan 结束（2026-12-04 定）：Codex 只交出一个 `plan` 条目，没有审批请求。aibo 把它当普通回复显示，不加“实施”按钮；用户在输入框把协作模式切回 default，再发下一轮。
- 拒绝回答（2026-12-04 定）：沿用问题卡的“拒绝”，回 `{"answers":{}}`。回合被中断时不回挂起的请求（Codex 自己发 `serverRequest/resolved` 撤销），只把问题卡标成过期。
- `isSecret`：0.172.0 的模型提不出保密题，但仍照 35、36 的做法支持遮挡和不落库。

## 步骤

- [x] 定下 plan 协作模式的呈现方式（ADR 0012）
- [x] 探测：`collaborationMode/list` 的返回；切到 plan 后 Codex 是否报告当前协作模式（`thread/settings/updated` 一类）
- [x] 探测：拒绝回答（空 `answers` / 错误）、回合中断时 Codex 的表现
- [x] Codex：支持 plan 协作模式
- [x] Codex：`item/tool/requestUserInput` 转成 35 的提问请求；回答转回 `answers`；`isSecret` 的输入在界面上遮挡、不写进日志
- [x] 测试：用 `codex_ask_plan.jsonl` 里的真实请求做解析和回答的测试
- [x] 用真实的 Codex 实测：plan 模式提问 → 回答 → 模型拿到答案

## Comments

- 2026-12-04 探测记录见 [37 Codex 的协作模式与提问](../research/37-codex-plan-mode.md)。已实测预设、当前模式报告、跨轮保留和切回 default。模型连接失败，拒答、中断挂起提问、正式方案和秘密题仍需复跑。
- 2026-12-04（Claude）：模型探测在沙箱外复跑成功，结果见研究记录末尾的“实测补充”。要点：plan 结束只有一个 `plan` 条目，没有审批请求；`collaborationMode` 省略时沿用上一轮；拒绝时回 `{"answers":{}}`（JSON-RPC 错误到模型那里也变成空答案）；中断时 Codex 自己撤销挂起的请求；模型提不出 `isSecret: true`。
- 2026-12-04（Codex）实现了 Codex 输入框中的协作模式选择，使用 `collaborationMode/list` 返回的预设名称，并将选择存入会话。切回 Default 会在下轮显式发送 `mode: "default"`。提问沿用现有问题卡，拒答发送空映射，中断和撤销会让卡片过期。计划正文仍是普通回复。真实记录测试覆盖了回答、拒答、中断、预设、切换和恢复，假 Agent、Shell Tester 及 `OpenVersion` 备份测试通过。
- 验证时将 Staticcheck 缓存移至可写的临时目录。项目检查中的 `TestCancelProbeTree` 在沙箱内失败，单独排除该测试后，竞态检查通过。未验证已登录 Codex 的实时问答，留待在沙箱外运行 `AIBO_CONTRACT=1 go test ./internal/agent/codex -run '^TestContractPlanQuestion$' -v`。

验收（Claude，2026-12-04）：看过 diff，做法和“已定”一致。协作模式是独立的可选能力（`agent.CollaborationModeLister`、`Turn.CollaborationMode`、`CollaborationModeReported`），会话的选择存进新列 `collaboration_mode`（追加迁移，`TestBackupBeforeUpgrade` 已覆盖）。提问的拒绝回 `{"answers":{}}`；中断和 `serverRequest/resolved` 时不回 Codex，只发 `ApprovalExpired` 让问题卡过期。改了一处：`store.go` 里 `SetReadDirs` 的注释被挪到了新函数上方，已放回原处。在本机完整跑 `scripts/check.sh`（含 `-race`）通过。真实 Codex 的 `TestContractPlanQuestion` 跑了 6 次：5 次通过（17–30 秒，有一次 203 秒），第 1 次在 4 分钟的等待上限超时。另做了一次调试运行，问题确实到达了工作台（待答提问 1 个），所以那次超时应是 Codex 回复慢，不是丢了提问。
仍未验证：实机看协作模式开关和 Codex 问题卡的样子；plan 交出计划后切回 default 再实施的完整流程（协议层已由探测 lifecycle.jsonl 证实）。
