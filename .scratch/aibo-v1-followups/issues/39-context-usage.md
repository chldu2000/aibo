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

- [ ] `agent` 层事件 + fake Agent
- [ ] 三个适配器解析，各配 testdata 测试（Codex 用 `last` 不用 `total`；Claude 排除子 Agent）
- [ ] 迁移 + store 读写测试
- [ ] 工作台转发、上下文重置时清空，配测试
- [ ] 会话详情显示，配外壳测试（有上限、无上限、未知三种）
- [ ] GLOSSARY
- [ ] `scripts/check.sh` 通过
- [ ] 实机分别用 Claude Code、Codex、一个 ACP Agent 看数字是否合理，压缩后是否下降，重启 aibo 后是否还在

## Comments
