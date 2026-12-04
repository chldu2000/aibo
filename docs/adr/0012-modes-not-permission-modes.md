# 0012：“权限模式”改称“模式”，Codex 的协作模式是另一个开关

**Status:** accepted（取代 ADR 0003 里“权限模式”的叫法；0003 的其余决定照旧）

## Context

ADR 0003 让每家 Agent 用自己的模式列表，叫它“权限模式”。当时只看了 Claude Code 和 Codex 的 `/permissions`，两者确实是权限。之后接入的 Agent 和 Codex 的 plan 说明，这个切换在多数 Agent 里并不管权限：

| Agent | 主要的会话级切换 | 权限在哪里 |
|---|---|---|
| Claude Code | `default`、`acceptEdits`、`plan`、`auto`、`dontAsk`、`bypassPermissions`，一个列表 | 同一个列表 |
| Codex | `/permissions` 的四个预设（沙箱 × 审批策略 × 审批者） | 同一个开关；另有“协作模式” `default` / `plan`（`/plan`，每轮的参数），只带模型、推理强度和开发者指令，不改沙箱 |
| OpenCode（ACP） | session mode `build`、`plan`（内置的 Agent 角色） | `opencode.json` |
| Cursor（ACP） | session mode `agent`、`plan`、`ask` | 启动参数和 `cli-config.json` |

ACP 协议里的 session mode 也只是“Agent 的模式”，含义由 Agent 定。ADR 0003 的 ACP 补充已经把 OpenCode 的 `build`、`plan` 算作权限模式，名字和实际含义从那时起就对不上了。工单 37 要接 Codex 的 plan，它既不是权限，也放不进 Codex 已有的权限列表。

## Decision

1. 这个概念改称**模式**：Agent 自己主要的那个会话级切换，列表、名字和说明都用 Agent 自己的。Claude Code 的权限模式、Codex 的 `/permissions` 预设、ACP 的 session mode 都是各自的模式。工作台和外壳照旧只认 `Risk`、`ReadOnly`、`Unavailable` 三个语义字段（ADR 0003），这三个字段本来就不依赖“权限”的含义。
2. Codex 的**协作模式**是模式之外的第二个开关，和模式并列，只有提供它的 Agent 才显示。aibo 不把两者合成一个列表。
3. 代码跟着改名：`agent.PermissionMode` → `agent.Mode`，相关的注释、界面文字（“权限模式：…”→“模式：…”）和文档一并改。数据库里会话存的是模式 ID（列名沿用早年的 `approval_level`），不需要迁移。

## Considered Options

- **保留“权限模式”，只在词汇表里注明 ACP 的例外。** 改动最小，但名字会继续误导：用户和读代码的人都会以为 OpenCode 的 `plan` 管的是权限，Codex 的 plan 也没有地方放。
- **把 Codex 的协作模式并进模式列表**（Read only + Plan、Full access + Plan……）。只用一个菜单，但会出现八个 Codex 里没有的组合名字，违背 ADR 0003“用 Agent 自己的列表和名字”。Codex 自己就是两个开关。
- **拆成“权限”和“工作方式”两个通用维度，每家都放进去。** Claude Code 的 `plan` 和 `acceptEdits` 在同一个列表里互斥，拆不开；Cursor、OpenCode 的权限不在会话里切换。通用的两个维度在多数 Agent 上会有一个是空的。

## Consequences

- 加第二个开关的 Agent 只有 Codex。以后别的 Agent 再有类似的独立切换，照协作模式的做法加，而不是并进模式。
- 在输入框的模式旁边选择 Codex 的协作模式。会话记住选择，两轮之间可以切换。Plan 中 Codex 提问时，问题卡会把答案交回当前轮。Codex 交付的计划显示为普通回复。要开始实施，切回 Default 后发送下一条消息。
- 只读的判断仍看 `ReadOnly`。Codex 的协作模式不改沙箱，plan 下是否只读由当时的模式决定。
