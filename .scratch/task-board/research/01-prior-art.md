# 已有产品怎样把看板任务委派给编码 Agent

回答 [01 号问题](../issues/01-prior-art.md)。资料抓取于 2026-12-02，只用官方文档和源码。每条结论后附出处；"文档未写"表示查过的官方页面里没有这项说明，不代表产品没有这项行为。

调查了六个产品：

1. GitHub Copilot cloud agent（原 coding agent）：把 issue 指派给 Copilot
2. GitHub 上的第三方 Agent（Claude、Codex）：同一套指派入口
3. Vibe Kanban：本地看板加工作区（文档和源码都看了，源码版本是 `85f224c`）
4. Linear 的 Agent 平台：给第三方 Agent 用的委派协议
5. 接在 Linear 上的 Agent：Cursor（文档已改名为 Grok Build）和 OpenAI Codex
6. Claude Code GitHub Actions：在 issue 里 `@claude`

下文说的"已定形状"指[地图](../map.md) Notes 里的决定。

---

## 1. GitHub Copilot cloud agent

**对应关系：一个任务对应一个 PR，一个 PR 上可以有多次会话。**

- 一次任务只开一个 PR、只在一个分支上工作："Copilot can only work on one branch at a time and can open one pull request per task."（[About cloud agent](https://docs.github.com/en/copilot/concepts/agents/cloud-agent/about-cloud-agent)）
- 用户在 PR 评论里 `@copilot` 就能继续迭代，后续会话记得同一 PR 上之前会话的上下文："Copilot remembers context from previous sessions on the same pull request"（[Use cloud agent on GitHub](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-on-github)）。所以 PR 和会话是一对多。
- 一个 issue 可以同时指派给多个 Agent，每个都开自己的草稿 PR："Assign an issue to Claude, Codex, Copilot, or all three using the Assignees dropdown … The selected agent or agents will automatically begin work and submit a draft pull request"（[GitHub changelog 2026-02-04](https://blog.github.com/changelog/2026-02-04-claude-and-codex-are-now-available-in-public-preview-on-github/)）。

**状态推进**

- 指派以后，Copilot 开始工作、开 PR，"then request a review from you when it's finished"（[Use cloud agent on GitHub](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-on-github)）。
- 任务 API 的状态有 `queued`、`in_progress`、`completed`、`failed`、`idle`、`waiting_for_user`、`timed_out`、`cancelled`（[Use cloud agent via the API](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-via-the-api)）。这是**运行**的状态，不是 issue 的状态。
- 关于 issue 自身状态（open/closed）的自动变化，查过的文档都没写。
- 终点由人决定："Copilot cloud agent cannot mark its pull requests as "Ready for review" and cannot approve or merge a pull request." 发起任务的人也不能批准这个 PR："Prevents the user who asked Copilot cloud agent to create a pull request from approving it."（[Risks and mitigations](https://docs.github.com/en/copilot/concepts/agents/cloud-agent/risks-and-mitigations)）

**Agent 的工具和权限**

- 只能推一个新建的 `copilot/` 分支："a new `copilot/` branch is created for Copilot, and the agent can only push to that branch."；"Copilot cloud agent can only perform simple push operations."（[Risks and mitigations](https://docs.github.com/en/copilot/concepts/agents/cloud-agent/risks-and-mitigations)）
- 代码审查之前不跑 Actions："By default, workflows are not triggered until Copilot cloud agent's code is reviewed"；默认有联网防火墙（同上）。
- GitHub MCP 服务器默认只能读当前仓库："the GitHub MCP server only provides access by default to context in the repository where the agent is working"（[About cloud agent](https://docs.github.com/en/copilot/concepts/agents/cloud-agent/about-cloud-agent)）。
- 只有对仓库有写权限的人能触发："Only users with write access to the repository can trigger Copilot cloud agent to work."（[Risks and mitigations](https://docs.github.com/en/copilot/concepts/agents/cloud-agent/risks-and-mitigations)）。PR 评论里也只理会有写权限的人（[Use cloud agent on GitHub](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-on-github)）。
- 文档没提供"Agent 改 issue 字段"之类的专用工具。Agent 的产出全部落在自己的分支和 PR 上。

**委派时用户选什么**（[Use cloud agent on GitHub](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-on-github)）

- 在 issue 的 Assignees 里选 Copilot，然后弹出"Assign to Copilot"对话框，里面有：
  - **Optional prompt**：附加指示；
  - **Repository**：默认是 issue 所在仓库；
  - **Base branch**：默认是仓库默认分支；
  - **Custom agent**：仓库、组织或企业级的自定义 Agent；
  - **Model**：可选推理强度。
- API 的 Agent Assignment 字段与此对应：`target_repo`、`base_branch`、`custom_instructions`、`custom_agent`、`model`（[Use cloud agent via the API](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-via-the-api)）。
- 不用选工作分支：Copilot 自己新建 `copilot/` 分支（[Risks and mitigations](https://docs.github.com/en/copilot/concepts/agents/cloud-agent/risks-and-mitigations)）。

**Agent 拿到的初始内容**

- "it gets sent the issue title, description, any comments that currently exist, and any additional instructions you provide"，另加仓库的自定义指示。
- 指派之后 issue 上的新评论 Agent 看不到："Copilot will not be aware of, and therefore won't react to, any further comments"。文档建议改到 Copilot 开的 PR 里评论。（[Use cloud agent on GitHub](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-on-github)）

**审查入口**

- 就是 PR：Copilot 请你审查；评论里 `@copilot` 让它修改。
- 会话日志显示"the work and tools used"，但"do not replace your own review and testing"（[About cloud agent](https://docs.github.com/en/copilot/concepts/agents/cloud-agent/about-cloud-agent)）。
- PR 上有 **View session** 按钮，打开后能看完整的活动日志（[GitHub changelog 2026-02-04](https://blog.github.com/changelog/2026-02-04-claude-and-codex-are-now-available-in-public-preview-on-github/)）。

## 2. GitHub 上的第三方 Agent（Claude、Codex）

- 入口和 Copilot 相同："Assign the agent to an existing issue in a repository."
- 委派时可以选 Agent 和模型："When starting a task with a third-party agent, you can select the AI model used by the agent."
- 权限和 Copilot 一样："are subject to the same security protections, mitigations, and limitations as Copilot"
- 完成后同样 "will request a review from you"。
- 以上都出自 [About third-party coding agents](https://docs.github.com/en/copilot/concepts/agents/about-third-party-coding-agents)。
- 要点是：**换 Agent 不换流程**。Agent 只是指派时的一个选项，权限、分支和审查入口都由平台统一给。

## 3. Vibe Kanban

项目公告"Vibe Kanban is sunsetting"（[README](https://github.com/BloopAI/vibe-kanban)），但源码和文档仍可读，而且它和 aibo 最像：都是本地运行、接多种 CLI Agent 的看板。

**对应关系：issue 对多个工作区，工作区对多个会话。**

- 一个 issue 可以关联多个工作区，文档建议用来"running agents in parallel on different parts of the same feature"（[Issue Management](https://vibekanban.com/docs/issue-management.md)）。
- 一个工作区里可以有多个会话："Sessions are conversation threads with coding agents within a workspace."；"All sessions within a workspace share the same repositories and git state."；每个会话可以用不同的 Agent，"Each session remembers which agent it's using."（[Sessions](https://vibekanban.com/docs/workspaces/sessions.md)）
- 每个工作区有自己的 git worktree 和自动生成的工作分支（[Creating Workspaces](https://vibekanban.com/docs/workspaces/creating-workspaces.md)）。

**状态推进**

- 默认列是 To do、In progress、In review、Done；Backlog 和 Cancelled 默认隐藏。用户可以拖动卡片改状态。（[Issue Management](https://vibekanban.com/docs/issue-management.md)）
- 源码里还有三条**系统自动**推进的规则：
  - **第一个**工作区建好时，如果 issue 还在 Backlog 或 To do，就移到 In progress；子 issue 的父 issue 也一起移。如果 issue 没有负责人，就把建工作区的人设为负责人。（[`sync_issue_from_workspace_created`](https://github.com/BloopAI/vibe-kanban/blob/85f224ca8c2b5789f9f0c3a0e0478407a143dad7/crates/remote/src/db/issues.rs#L637-L691)）
  - 关联的 PR 处于 open 状态时，移到 In review。
  - 关联的 PR **全部**合并后，或工作区不经 PR 直接在本地合并后，移到 Done。（[`sync_status_from_workflow_signal` 等](https://github.com/BloopAI/vibe-kanban/blob/85f224ca8c2b5789f9f0c3a0e0478407a143dad7/crates/remote/src/db/issues.rs#L520-L599)）
- 也就是说，进入"完成"是由 git 事件（合并）触发的，不需要用户在看板上确认。

**Agent 的工具和权限**

- 有自带的 MCP 服务器，工具包括：
  - 读写 issue：`list_issues`、`get_issue`、`create_issue`、`update_issue`、`delete_issue`，以及打标签、指派、建 issue 关系；
  - 管理工作区和会话：`start_workspace`、`create_session`、`run_session_prompt`、`get_execution`；
  - 改仓库脚本：`update_setup_script` 等。
  
  完整列表见 [Vibe Kanban MCP Server](https://vibekanban.com/docs/integrations/vibe-kanban-mcp-server.md)。
- `update_issue` 接受任意 `issue_id`，可以改标题、描述和**任意状态**，源码里没有"只能改自己的 issue"或"不能改到 Done"的限制（[remote_issues.rs#L483-L548](https://github.com/BloopAI/vibe-kanban/blob/85f224ca8c2b5789f9f0c3a0e0478407a143dad7/crates/mcp/src/task_server/tools/remote_issues.rs#L483-L548)）。
- MCP 服务器有两种模式（[tools/mod.rs#L50-L70](https://github.com/BloopAI/vibe-kanban/blob/85f224ca8c2b5789f9f0c3a0e0478407a143dad7/crates/mcp/src/task_server/tools/mod.rs#L50-L70)）：
  - `global` 模式开放全部工具；
  - `orchestrator` 模式只开放上下文、工作区和会话工具，不含 issue 工具，并且去掉了 `list_workspaces` 和 `delete_workspace`。
- 服务器启动时按当前目录反查所在工作区，用 `get_context` 告诉 Agent 关联的 issue ID、工作区和分支（[task_server/mod.rs](https://github.com/BloopAI/vibe-kanban/blob/85f224ca8c2b5789f9f0c3a0e0478407a143dad7/crates/mcp/src/task_server/mod.rs)）。
- 文档没说会自动给工作区里的 Agent 挂上这个服务器，需要在设置的"MCP Servers"里手动添加（[Vibe Kanban MCP Server](https://vibekanban.com/docs/integrations/vibe-kanban-mcp-server.md)）。

**委派时用户选什么**

- 在 issue 上点 **+** 新建工作区，或者关联一个已有工作区（[Issue Management](https://vibekanban.com/docs/issue-management.md)）。
- 新建工作区时要选（[Creating Workspaces](https://vibekanban.com/docs/workspaces/creating-workspaces.md)）：
  - 项目；
  - 一个或多个仓库；
  - 每个仓库的目标分支；
  - Agent。
- 工作分支和 worktree 都由系统自动生成，不用选："The branch name is auto-generated based on your task."
- 从 issue 新建时，第一条提示词预填为"标题 + 空行 + 描述"（[`buildWorkspaceCreatePrompt`](https://github.com/BloopAI/vibe-kanban/blob/85f224ca8c2b5789f9f0c3a0e0478407a143dad7/packages/web-core/src/shared/lib/workspaceCreateState.ts#L26-L37)）。

**审查入口**

- 工作区里的 Changes 面板，可以看统一视图或并排视图的 diff。
- 可以在 diff 行上留行内评论。评论不会立即发出，而是在用户下次发消息时一起发给 Agent，"The agent sees all inline comments as context and works through them."（[Reviewing Code](https://vibekanban.com/docs/reviewing-code.md)）
- 可以从工作区直接建 PR、rebase 和合并（[README](https://github.com/BloopAI/vibe-kanban)）。

## 4. Linear 的 Agent 平台

**对应关系：issue 对多个 AgentSession。**

- 每次被提及或被委派，都会自动建一个 `AgentSession`："An `AgentSession` is created automatically when an agent is mentioned or delegated an issue."
- 用户之后在同一会话里发的消息通过 `prompted` 事件送给 Agent。
- 以上见 [Agent Interaction](https://linear.app/developers/agent-interaction)。
- 文档没写一个 issue 最多能有几个会话。

**状态推进**

- 会话状态有 pending、active、awaitingInput、error、complete、stale，"Linear tracks session lifecycle automatically based on the last emitted activity"（[Agent Interaction](https://linear.app/developers/agent-interaction)）。**会话状态和 issue 状态是两套。**
- issue 状态由 **Agent 自己**推进。官方建议 Agent 开始工作时，"move the issue to the first status in `started`"，但 issue 已经在 started、completed 或 canceled 状态时就不动。（[Agent Best Practices](https://linear.app/developers/agent-best-practices)）
- 完成时 Agent 发一条 `response` 活动，Linear 会自动在讨论串里生成一条评论；需要用户介入时发 `elicitation` 或 `error`（同上）。
- 时限要求：webhook 必须在 5 秒内响应；会话创建后 10 秒内必须发出活动或更新外部链接，否则会话被标记为无响应（[Agent Interaction](https://linear.app/developers/agent-interaction)）。

**Agent 的工具和权限**

- Agent 是以 `actor=app` 安装的应用，靠 `app:assignable` 和 `app:mentionable` 两个 scope 分别获得"可被委派"和"可被提及"的能力。
- 委派时 Agent 被设为 delegate，**人仍然是负责人**。
- Agent 不能做项目成员或项目负责人；工作区管理员可以随时收回它的团队访问权限。
- 以上见 [Agents](https://linear.app/developers/agents)。
- Agent "can take most actions that human users can, depending on their granted scopes"，但不能登录、不能用管理功能（[Agents in Linear](https://linear.app/docs/agents-in-linear)）。
- 权限按 OAuth scope 和团队访问划分，**不是按 issue 划分**。

**委派时用户选什么**

- 只需要把 issue 指派给 Agent，或者 @ 它（[Agents in Linear](https://linear.app/docs/agents-in-linear)）。
- 仓库之类的选择不在委派那一刻做，而是靠工作区里预先写好的 guidance："Guidance can specify which repository to use for certain code changes."（同上）

**Agent 拿到的初始内容**

- `promptContext` 里有 issue 的标题、描述、标签、父 issue、项目、评论串和 guidance（[Agent Interaction](https://linear.app/developers/agent-interaction)）。

**审查入口**

- Linear 自己不提供代码审查界面。
- Agent 可以在 `AgentSession.externalUrls` 里放自己仪表盘的链接或 PR 链接（[Agent Interaction](https://linear.app/developers/agent-interaction)）。
- 用户在 issue 的活动流里看会话过程。

## 5. 接在 Linear 上的 Agent：Cursor（Grok Build）和 Codex

**Cursor**

`cursor.com/docs/integrations/linear` 现在重定向到 Grok Build 的文档，Linear 里的应用名仍是"Cursor"。

- **委派**：在负责人里选 Cursor，或者在评论里 `@Cursor`。
- **跟进**：运行中的 Agent 可以接收后续指示，"mention `@Cursor` in a Linear comment to provide additional guidance to a running Cloud Agent"。
- **选择方式**：仓库、分支和模型用 issue 文本里的内联语法 `[repo=…]`、`[branch=…]`、`[model=…]` 指定，或者用仓库标签。都没写就用仪表盘里的默认值。
- **回传**：Agent 在 Linear 里显示实时状态，完成后自动开 PR。
- **未写的部分**：issue 状态会不会变、一个 issue 能否同时有多个 Agent，文档都没写。
- 以上见 [Linear integration](https://docs.grok.com/build/agents-window/integrations/linear)。

**Codex**

- **委派**：可以像指派给同事一样指派给 Codex，或者在评论里 `@Codex`。
- **选择方式**：由 Linear 根据 issue 内容建议仓库，Codex 选最匹配的环境；也可以在评论里写明仓库。
- **跟进**：在讨论串里回复就是继续同一个对话。
- **回传**：完成后发一段总结和对话链接，"so you can create a pull request"。也就是说，PR 由用户自己从对话里开。
- **未写的部分**：issue 状态变化文档没写。
- 以上见 [Codex · Linear](https://learn.chatgpt.com/docs/third-party/linear)。

## 6. Claude Code GitHub Actions

- **对应关系**：每次 `@claude` 触发一次工作流运行。在 issue 上触发时，"Always creates a new branch for the work"（[capabilities-and-limitations](https://github.com/anthropics/claude-code-action/blob/main/docs/capabilities-and-limitations.md)）。自动化模式下，在 issue 上的运行提交到 `issue-N` 分支（[security.md](https://github.com/anthropics/claude-code-action/blob/main/docs/security.md)）。
- **状态**：Claude 只更新一条初始评论来报告进度，"Claude only acts by updating its initial comment"（[capabilities-and-limitations](https://github.com/anthropics/claude-code-action/blob/main/docs/capabilities-and-limitations.md)）。不改 issue 的状态。
- **权限**：
  - 默认只能推自己那条分支；
  - 不能批准 PR，也不能提交正式的 PR 审查；
  - 被要求不合并、不 rebase；
  - 默认不自动开 PR，只给一个预填好的 PR 创建链接，"The user must click the link and create the PR themselves"（[security.md](https://github.com/anthropics/claude-code-action/blob/main/docs/security.md)）。
  - 触发者必须有写权限，机器人默认不能触发（[Claude Code GitHub Actions](https://code.claude.com/docs/en/github-actions)）。
  - 工具白名单用 `--allowedTools` 控制（同上）。
- **委派时选什么**：交互模式下什么都不选，只写评论；模型、工具和分支都在工作流文件里预先配好（同上）。
- **审查入口**：用户自己开的 PR。

---

## 横向对照

| 维度 | Copilot / 第三方 Agent | Vibe Kanban | Linear 平台 | Cursor / Codex（经 Linear） | Claude Code Action | aibo 已定形状 |
|---|---|---|---|---|---|---|
| 任务 : 运行 | issue→多个 Agent 各一个 PR；PR→多次会话 | issue→多个工作区→多个会话 | issue→多个 AgentSession | 文档未写 | issue→多次运行，每次一条新分支 | 任务→先后多个会话 |
| 谁推进任务状态 | issue 状态文档未写；Agent 不能把 PR 标为 ready，也不能批准或合并 | 系统：建第一个工作区→进行中；PR open→In review；全部合并→Done。人可以拖动。Agent 可以用 MCP 改成任意状态 | Agent 自己移到 started（官方建议） | 文档未写 | 不改 | 委派→进行中（系统）；Agent→待审；人→完成或退回 |
| Agent 读写任务的工具 | 没有专门工具；GitHub MCP 默认只读当前仓库 | 全局 MCP，可读写**任何** issue；orchestrator 模式不开放 issue 工具 | 按 OAuth scope，团队范围，近似一个普通成员 | — | 只能更新自己那条评论 | 只读写自己的任务 |
| 委派时的选择 | 仓库、基准分支、自定义 Agent、模型、附加提示 | 项目、仓库、目标分支、Agent；工作分支和 worktree 自动生成 | 不选，靠预先写好的 guidance | 内联语法或默认值 | 不选，工作流里预配 | 只选负责 Agent；工作区由任务决定 |
| 隔离 | 每个任务一条 `copilot/` 分支 | 每个工作区一个 worktree 和一条分支 | 由 Agent 决定 | 云端环境 | 每次运行一条新分支 | **不隔离，直接用任务所属工作区** |
| 审查入口 | PR，加上 View session 日志 | Changes 面板的 diff，行内评论发回 Agent，然后建 PR 或合并 | issue 活动流加 externalUrls | PR 或对话链接 | 用户自己开的 PR | 未定 |

## 对 aibo 已定形状的反例与启示

**构成反例的**

1. **委派不做隔离。** 所有产品在每次委派时都给 Agent 一条独立的分支或一个独立的 worktree：
   - Copilot 新建 `copilot/` 分支（[Risks and mitigations](https://docs.github.com/en/copilot/concepts/agents/cloud-agent/risks-and-mitigations)）；
   - Vibe Kanban 每个工作区一个 worktree（[Creating Workspaces](https://vibekanban.com/docs/workspaces/creating-workspaces.md)）；
   - Claude Code Action 用 `issue-N` 或新分支（[security.md](https://github.com/anthropics/claude-code-action/blob/main/docs/security.md)）。

   aibo 定的是"在任务所属工作区新建会话"，同一工作区里并行的几个任务会互相改同一份文件。这个反例最强。可选的做法有两种：规格里明确写"同一工作区同时只委派一个任务"或"并行时用户自己负责"；或者把隔离（worktree）留作后续的委派选项。

2. **"完成"由 git 事件自动推进。** Vibe Kanban 在关联的 PR 全部合并或本地合并后，自动把 issue 移到 Done，开 PR 时自动移到 In review（[issues.rs#L520-L599](https://github.com/BloopAI/vibe-kanban/blob/85f224ca8c2b5789f9f0c3a0e0478407a143dad7/crates/remote/src/db/issues.rs#L520-L599)）。aibo 定的是"只有用户能移到完成"。aibo 没有 PR 这个环节，所以这个反例不直接适用，但它说明"待审"也可以由系统根据外部事件推进，不一定要 Agent 调工具。

3. **Agent 的看板权限很大。** Vibe Kanban 的 MCP `update_issue` 可以把任意 issue 改到任意状态（[remote_issues.rs](https://github.com/BloopAI/vibe-kanban/blob/85f224ca8c2b5789f9f0c3a0e0478407a143dad7/crates/mcp/src/task_server/tools/remote_issues.rs#L483-L548)）。Linear 的 Agent 按 scope 拿到接近普通成员的权限，并且官方建议它自己把 issue 移到 started（[Agent Best Practices](https://linear.app/developers/agent-best-practices)）。这两个产品和 aibo 的"只能读写自己的任务、只能移到待审"相反。不过调查的产品里**没有一个**把权限收窄到"只能改自己的任务"：最接近的是 Vibe Kanban 的 `orchestrator` 模式和 `get_context` 绑定当前 issue（[tools/mod.rs](https://github.com/BloopAI/vibe-kanban/blob/85f224ca8c2b5789f9f0c3a0e0478407a143dad7/crates/mcp/src/task_server/tools/mod.rs#L50-L70)），以及 Claude Code Action 只能更新自己那条评论。aibo 的做法更严，没有先例可抄，要自己在实现里保证。

4. **委派时可选的东西更多。** Copilot 让用户在委派时选基准分支、自定义 Agent、模型，并写附加提示（[Use cloud agent on GitHub](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-on-github)）。aibo 目前只定了"负责 Agent"。其中"附加提示"值得考虑，尤其是第二次委派做审查时，需要给出和描述原文不同的指示。这一点交给 03 号问题（委派的输入）。

**和已定形状一致的**（佐证）

- **任务对多次运行**：Vibe Kanban 的 issue 对多个工作区（[Issue Management](https://vibekanban.com/docs/issue-management.md)），Linear 每次提及或委派都新建一个会话（[Agent Interaction](https://linear.app/developers/agent-interaction)），GitHub 允许同一个 issue 同时指派给多个 Agent（[changelog](https://blog.github.com/changelog/2026-02-04-claude-and-codex-are-now-available-in-public-preview-on-github/)）。
- **会话状态和任务状态分开**：Linear 的 AgentSession 状态和 issue 状态是两套（[Agent Interaction](https://linear.app/developers/agent-interaction)）；Copilot 的任务运行状态（`waiting_for_user`、`failed` 等）也独立于 issue（[API](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-via-the-api)）。这和 aibo"实时状态只作为卡片徽标，不改列"一致。
- **最后一步由人做**：Copilot 不能把 PR 标为 ready，不能批准或合并，发起人也不能批准自己的 PR（[Risks and mitigations](https://docs.github.com/en/copilot/concepts/agents/cloud-agent/risks-and-mitigations)）；Claude Code Action 连 PR 都要人来开（[security.md](https://github.com/anthropics/claude-code-action/blob/main/docs/security.md)）。
- **第一条消息用任务原文**：Vibe Kanban 预填"标题 + 描述"（[workspaceCreateState.ts](https://github.com/BloopAI/vibe-kanban/blob/85f224ca8c2b5789f9f0c3a0e0478407a143dad7/packages/web-core/src/shared/lib/workspaceCreateState.ts#L26-L37)）；Copilot 发标题、描述、当时已有的评论和附加指示（[Use cloud agent on GitHub](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-on-github)）；Linear 的 `promptContext` 也包含评论（[Agent Interaction](https://linear.app/developers/agent-interaction)）。aibo 的第一版没有评论，所以"标题 + 描述 + ID"已经和这些产品对齐。
- **委派后修改描述不会同步给 Agent**：Copilot 明确说指派后的新评论 Agent 看不到（[Use cloud agent on GitHub](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-on-github)）。aibo 只在第一条消息里放描述原文，委派后改描述同样不会自动送达，规格里应该写明。

**对"尚未确定"各项的启示**

- **审查入口**：
  - 带看板的产品都把审查做在 diff 上。Vibe Kanban 的做法是：Changes 面板加上行内评论，评论攒到下一条消息一起发回同一个会话（[Reviewing Code](https://vibekanban.com/docs/reviewing-code.md)）。
  - Copilot 在 PR 上放 View session，审查时能跳回运行过程（[changelog](https://blog.github.com/changelog/2026-02-04-claude-and-codex-are-now-available-in-public-preview-on-github/)）。
  - 对 aibo 来说，"待审"卡片上最少要能打开对应的会话；能否看到工作区改动，取决于委派时有没有隔离（见反例 1）。
- **提醒**：
  - Copilot 完成后主动"request a review from you"（[Use cloud agent on GitHub](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-on-github)）。
  - Linear 用 `elicitation`、`error` 活动表示需要用户介入，用 `response` 自动生成完成评论（[Agent Best Practices](https://linear.app/developers/agent-best-practices)）。
  - aibo 可以把"Agent 移到待审"和"会话待审批或出错"当作两类提醒。
- **多次委派之间的上下文**：
  - Copilot 的做法是让后续会话挂在同一个 PR 上，"remembers context from previous sessions on the same pull request"（[Use cloud agent on GitHub](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-on-github)）。
  - Vibe Kanban 同一工作区里的会话共享 git 状态，但不共享对话（[Sessions](https://vibekanban.com/docs/workspaces/sessions.md)）。
  - 两个产品都**没有**自动把前一次对话注入新会话。aibo 可以在第二次委派时附上前一次会话的会话引用，这比它们多走了一步，但没有先例可以参考。
