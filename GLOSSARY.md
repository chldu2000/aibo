# aibo

一个多 Agent 工作台：在一个桌面应用里托管多个外部 Agent，并允许把一个 Agent 的会话以引用的形式交给另一个 Agent。

## Language

**工作台 (Workbench)**:
aibo 应用本体，托管并串联多个 Agent。
_Avoid_: 客户端, IDE, 平台

**Agent**:
由第三方提供、作为独立进程运行的编码 Agent（如 Claude Code、Codex CLI），工作台不实现其推理逻辑。
_Avoid_: 模型, LLM, bot

**会话 (Session)**:
用户与某一个 Agent 之间的一段连续对话。aibo 记录的是会话中实际发生过的一切，不随 Agent 上下文的压缩而改变。
_Avoid_: 对话, thread, chat

**消息 (Message)**:
会话时间线上的一个条目：用户消息、Agent 回复、工具调用（连同其结果）或计划。会话引用的最小单位。思考内容附属于回复，不是独立的消息。
_Avoid_: 事件, item, 条目

**轮次 (Turn)**:
一条起始的用户消息、之后追加到其中的用户消息，加上 Agent 为它们所做的全部处理。消息属于哪个轮次由记录写明，不靠位置推断；重试沿用原来的轮次。压缩上下文也是一个轮次，没有用户消息。轮次有记录之前的旧消息，仍按每条用户消息开始一组。
_Avoid_: 回合, round

**结束原因 (End Reason)**:
一个轮次为什么结束：完成、取消、受限、拒绝、失败或未知。由适配器从 Agent 的原话对应而来，原话一并保留；Agent 没说、说了不认识的，或中途退出，都是未知。只有完成算成功。
_Avoid_: 停止原因, 退出码, 状态

**递交状态 (Delivery State)**:
一条用户消息交给 Agent 的进度：递交中、已递交、已接收、失败或结果未知。写入进程只算已递交，Agent 明确确认后才算已接收，并记下确认依据；已接收不表示模型已经读到。结果未知的消息不能自动重发。
_Avoid_: 发送状态, 已读, 已送达

**会话引用 (Session Reference)**:
指向某个会话的句柄，连同一份简短概要交给一个会话（可以是另一个 Agent 的会话，也可以是源会话自身）；接收方按需通过工具读取被引用会话的细节，而不是收到完整副本。
_Avoid_: 会话转发, 会话复制, handoff, 上下文粘贴

**文件提及 (File Mention)**:
用户在消息里用 `@` 指给 Agent 的一个文件或目录（会话工作区里的，或可读的源工作区里的）。Agent 只拿到路径，自己去读，读到的是当时的内容；不像会话引用那样是创建时的快照（ADR 0004）。
_Avoid_: 文件引用, 附件, 文件快照

**附件 (Attachment)**:
用户随消息交给 Agent 的一张图片（粘贴、拖入或选择）。工作台把它复制一份存进数据目录，Agent 的模型直接看到图片本身；和文件提及不同，它是发送时的快照，不是路径（ADR 0006）。
_Avoid_: 图片引用, 上传, 文件提及

**引用范围 (Reference Range)**:
会话引用所指向的一段连续消息；引用整个会话即覆盖全部消息的范围。引用在创建时固定，是快照而非实时视图。
_Avoid_: 选区, 片段

**引用概要 (Reference Brief)**:
随会话引用一起交给接收方 Agent 的简短说明，由工作台在创建引用时按规则生成并固定；它也是引用卡片展开后显示的内容。
_Avoid_: 摘要, summary

**工作区 (Workspace)**:
会话所属的项目目录；Agent 在其中运行。会话引用可以跨工作区。
_Avoid_: 项目, folder, repo

**源工作区 (Source Workspace)**:
被引用会话所属的工作区。接收方会话在收到跨工作区的引用后，可以只读地访问它。
_Avoid_: 来源目录, 原项目

**Agent 上下文 (Agent Context)**:
Agent 当前实际保留、用于推理的内容；可能因上下文压缩而少于会话记录。
_Avoid_: 记忆, memory

**上下文压缩 (Context Compaction)**:
Agent 为节省上下文而丢弃或概括早期内容的行为；aibo 在会话中以压缩标记记下其位置，压缩标记不是消息。
_Avoid_: compact, 摘要化, 截断

**上下文重置 (Context Reset)**:
Agent 上下文被完全清空、改由一个新的原生会话继续的情况；aibo 在会话中以上下文重置标记记下其位置，会话本身照常延续。
_Avoid_: 重开会话, 会话迁移

**上下文占用 (Context Usage)**:
Agent 上下文当前占用的 token 数及其上限，以 Agent 最近一次上报为准；上下文重置后归为未知，直到新的原生会话上报。
_Avoid_: 用量, token 消耗, usage

**原生会话 (Native Session)**:
Agent 自己保存的会话（如 Claude 的 session、Codex 的 thread）。一个会话同一时刻只对应一个原生会话，历史上可以先后对应多个；aibo 只记录其 ID。
_Avoid_: 底层会话, Agent 会话

**Agent 命令 (Agent Command)**:
用户在消息开头以 `/` 调用、由 Agent 自己提供的能力，包括 Agent 的内置命令和用户或项目定义的命令与 skills；工作台不实现它们，只负责让用户发现并调用。
_Avoid_: 斜杠命令, 技能, 指令

**审批请求 (Approval Request)**:
Agent 在执行操作前向用户请求许可；其结果记为对应工具调用的属性。
_Avoid_: 权限弹窗, permission prompt

**提问 (Question)**:
Agent 在回合中向用户要答案的审批请求。用户可以选择选项、自己输入或拒绝回答。

**模式 (Mode)**:
会话所属 Agent 自己主要的那个会话级切换，用 Agent 自己的列表和名字（如 Claude Code 的 Accept edits、Plan，Codex 的 Ask for approval，OpenCode 的 build、plan），见 ADR 0003、0012。每种模式带风险等级（安全、注意、危险），危险的模式切换前要再确认；ACP Agent 的风险等级来自 Agent 配置，没有标注的为注意。
_Avoid_: 权限模式, permission mode, 审批档位, approval level, 沙箱级别

**协作模式 (Collaboration Mode)**:
Codex 在模式之外的第二个会话级切换，默认或 Plan；改变 Agent 的工作方式，不改变它能做什么。见 ADR 0012。
_Avoid_: 计划模式（指 Codex 的协作模式时）

**归档 (Archive)**:
会话从工作区分组中隐藏、但数据与引用都保持有效的状态；移除工作区时其会话转为归档。
_Avoid_: 隐藏, 收起

**任务 (Task)**:
任务看板上的一张卡片，描述一件要交给 Agent 做的事。任务属于一个工作区，处在待办、进行中、待审、完成之一；可以先后关联零个或多个会话。它不是会话，也不是轮次。
_Avoid_: 工单, issue, ticket, 卡片

**委派 (Delegation)**:
用户把一个任务交给某个 Agent：工作台在任务所属的工作区为它新建一个会话，以任务内容开场，并把会话关联到任务。每次委派都是一个新会话；在已有会话里继续对话不算委派。
_Avoid_: 分配, 指派, assign, dispatch
