# 已有产品怎样把看板任务委派给编码 Agent

Type: research
Label: wayfinder:research
Status: resolved

## Question

调研把看板或 issue 委派给编码 Agent 的现有产品（如 Vibe Kanban、GitHub Copilot coding agent 的"把 issue 指派给 Copilot"、Linear 的 Agent 集成，以及其他同类工具），逐项记下：任务与 Agent 会话/运行的对应关系（一对一还是一对多）；任务状态由谁、在什么事件下推进；Agent 拿到哪些工具读写任务、权限多大；委派时用户要选什么（Agent、分支或 worktree、权限）；完成后的审查入口长什么样。只收一手资料（官方文档、源码），标出哪些对 aibo 的已定形状（见地图 Notes）构成反例。

## Answer

调研结果放在分支 `research/task-board-prior-art` 上，不合并：[调研全文](https://github.com/chldu2000/aibo/blob/research/task-board-prior-art/.scratch/task-board/research/01-prior-art.md)。调查的产品有 Copilot、GitHub 第三方 Agent、Vibe Kanban、Linear、Cursor/Codex 经 Linear 接入，以及 Claude Code Action。

- 一个任务对应多次运行、运行状态和任务状态分开、最后一步由人来做：这三点都有先例，和 aibo 已定的形状一致。
- **最强的反例是隔离**：所有产品每次委派都给一条独立分支或一个 worktree。aibo 在同一工作区并行委派，会互相改动同一份文件。这个问题交给"委派时用户要选什么"来定。
- 状态推进：Vibe Kanban 跟着 git 事件自动推进，Linear 让 Agent 自己把任务移到 started。
- 权限：没有任何产品把 Agent 的权限收窄到"只能改自己的任务"。aibo 的做法更严，没有现成做法可以照搬。
- 委派时的输入：Copilot 允许另写附加提示。委派之后再改描述或评论，Agent 收不到；规格里要写明这一点。
- 审查入口通常是 diff 或 PR，加上会话日志。aibo 的"待审"至少要能打开会话；能不能看到改动，取决于委派时有没有隔离。
