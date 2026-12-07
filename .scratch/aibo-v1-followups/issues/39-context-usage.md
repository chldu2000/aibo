# 39: 在会话详情里显示上下文占用

**What to build:** 在会话详情的“运行”一节显示 Agent 上下文用了多少、上限多少，并存进数据库，重启后立刻能看到。三家协议都会报这个数，aibo 现在全部丢弃。

**Status:** ready-for-agent

## 已定

- **位置**：只放在会话详情（`internal/shell/details.go` 的 `details`），“运行”一节，排在“进程”之后，行名“上下文”。别处不显示。
- **形式**：文字加一条细进度条，如 `42.1k / 200k（21%）`。上限未知时只显示已用量，如 `42.1k`；从未收到上报时显示“未知”（muted）。
- **不提醒**：接近上限也不变色、不弹提示、不发通知。
- **要入库**：存在 `sessions` 表，重启后显示上次的值，Agent 进程没运行时也显示。
- **不显示费用**：ACP 的 `cost`、Claude 的 `costUSD` 一律忽略，不解析、不入库。

## 现状

- ACP：`internal/agent/acp/updates.go:73` 收到 `usage_update` 直接 return。
- Codex：`internal/agent/codex/notices.go:30` 把 `thread/tokenUsage/updated` 列为已知、不处理。
- Claude Code：解析时不读 `usage` / `modelUsage`。

## 各家的数据（取自已有 testdata / 探测记录）

| Agent | 来源 | 已用 | 上限 |
|---|---|---|---|
| ACP | `session/update` 的 `usage_update` | `used` | `size` |
| Codex | `thread/tokenUsage/updated` | `tokenUsage.last.inputTokens + last.outputTokens` | `tokenUsage.modelContextWindow` |
| Claude Code | 主线 `assistant` 消息（`parent_tool_use_id` 为 null）的 `message.usage` | `input_tokens + cache_creation_input_tokens + cache_read_input_tokens` | `result.modelUsage[<model>].contextWindow`，turn 结束才有 |

样本：`internal/agent/acp/testdata/opencode-*.jsonl`、`internal/agent/codex/testdata/edit-0.172.0.jsonl`、`internal/agent/claude/testdata/t1.jsonl`。

## 要注意

- Codex 的 `total` 是整个 thread 的累计，会超过窗口，必须用 `last`。
- Claude Code 要排除子 Agent 的消息；第一个 turn 结束前不知道上限，只能显示已用量。上限按当前模型取，切模型后跟着变。
- ACP 的 `usage_update` 是可选的，不发的 Agent 就一直是“未知”。
- 上下文压缩之后用量会骤降：一律以最新值覆盖，不累加。上下文重置（换了新的原生会话）时清空为未知，等新原生会话上报。
- 已用量和上限各自更新：只来了其中一项时，另一项保留旧值（Claude 的上限只在 turn 结束才到）。
- 写库别太频繁：Claude 每条 assistant 消息都会带 usage，可以只在值变化时写，或 turn 结束时写一次，运行中的值先放内存。

## 实现

- `agent` 层加统一事件，暂定 `ContextUsage{Used, Size int}`（0 表示未知），fake Agent 支持发送。
- ACP、Codex、Claude 三个适配器解析并上报。
- `internal/store/store.go` 追加迁移：`ALTER TABLE sessions ADD COLUMN context_used INTEGER NOT NULL DEFAULT 0; ALTER TABLE sessions ADD COLUMN context_size INTEGER NOT NULL DEFAULT 0;`（不改旧迁移）。`model.Session` 加对应字段。
- 工作台收到事件后更新会话并转发给外壳。
- 外壳：`locales/zh-Hans.json`、`en.json` 加行名和“未知”等文字，用 `go tool mygo generate` 重新生成 catalog。
- GLOSSARY 加“上下文占用 (Context Usage)”：Agent 上下文当前占用的 token 数及其上限，以 Agent 最近一次上报为准。

## 步骤

- [x] `agent` 层事件 + fake Agent
- [x] 三个适配器解析，各配 testdata 测试（Codex 用 `last` 不用 `total`；Claude 排除子 Agent）
- [x] 迁移 + store 读写测试
- [x] 工作台转发、上下文重置时清空，配测试
- [x] 会话详情显示，配外壳测试（有上限、无上限、未知三种）
- [x] GLOSSARY
- [x] `scripts/check.sh` 通过
- [ ] 实机分别用 Claude Code、Codex、一个 ACP Agent 看数字是否合理，压缩后是否下降，重启 aibo 后是否还在

## Comments

三个适配器通过 `agent.ContextUsage` 上报。工作台分别合并已用量和上限，仅在数值变化时写库，并通过现有会话变更通知刷新详情。上下文压缩后的上报覆盖旧值。上下文重置或更换原生会话时清空内存和数据库中的值。详情的“运行”一节在“进程”后显示“上下文”，Agent 停止后仍可从库中读取。仅已知上限时显示“未知 / 上限”，此时无法计算进度。中英文目录已重新生成。

回放测试使用现有 ACP 和 Codex 抓取记录，并从 Claude 的 `claude_switch.jsonl` 复制实际的 assistant 和 result 帧。Claude 的旧子 Agent 抓取没有 assistant 用量字段，测试补入了同样结构的用量，验证子 Agent 的用量和模型均不会影响主线。另有迁移前备份、存储往返、假 Agent 更新与重置，以及重新打开数据库后的详情显示测试。

格式、vet、Staticcheck 和文件长度检查通过。Staticcheck 使用沙箱可写的临时缓存。完整 `scripts/check.sh` 在已知的 Windows `TestCancelProbeTree` 处失败，子进程未在测试期限内退出。单独运行时，常规套件和脚本覆盖的 race 套件均在排除该测试后通过。未运行需要登录的真实 Agent 契约测试，也未在桌面应用中验证三个真实 Agent 的占用数值、压缩后的变化或重启恢复。GLOSSARY 词条由用户补充。

验收（Claude，2026-12-07）：逐项看过 diff，符合“已定”各条：Codex 取 `last` 不取 `total`；Claude 只计主线 assistant，上限按主线模型从 `result.modelUsage` 取；ACP、Claude 的费用均未解析；迁移只追加并有 `OpenVersion` 测试；原生会话更换、上下文重置、恢复时内存和库里都清零。另有两处超出工单、但合理的改动：Codex `session.notify` 多传 thread ID，丢弃换 thread 后迟到的旧 thread 通知；上限已知、已用量未知时显示“未知 / 200k”。在本机完整跑 `scripts/check.sh`（含 `-race`）通过，`TestCancelProbeTree` 未复现失败。契约测试（`AIBO_CONTRACT=1`）：带新断言的 Claude `TestContractToolCallAndResume`、Codex `TestContractTwoThreadsCommandAndResume`、`TestContractOpenCode` 均通过；Claude `TestContractModelAndEffort`、Codex `TestContractSidebarCommandStream`、`internal/contract` 的 `Approvals`/`Discovery`/`SignedOut` 失败，在未改动的 HEAD 上同样失败，与本次无关。GLOSSARY 已补“上下文占用”。未验证：Claude 的 1M 上下文模型下 `modelUsage` 的键是否与 assistant 的 `model` 一致（录到的样本里都一致；若不一致，上限会显示为未知）；实机界面未打开看过。
