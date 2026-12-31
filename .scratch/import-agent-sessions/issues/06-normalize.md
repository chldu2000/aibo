# 将历史记录还原为可保存的时间线

Status: resolved
Blocked by: 01

## 实施范围

在工作台统一映射用户、回复、计划、工具和附件占位。定义可版本化的前缀比较规则，纳入角色、正文、工具关联及稳定标识，忽略传输分块和等价空字段。

## 验收条件

- 不同分块和空 metadata 不造成冲突。正文、顺序、工具归属改变可被发现，内容相同的相邻两条消息都保留。
- 缺结果不显示成运行中。历史命令、路径与授权文本不触发执行、文件读取或放行，诊断信息无正文。

依据[历史会话导入提案](../spec.md)。完成时在本文件记录实现、测试结果与未验证事项。

## Comments

### 2026-12-31 实现说明

代码在 `internal/workbench/history_normalize.go`（映射）和 `history_normalize_boundary.go`（前缀比较），测试在 `history_normalize_test.go`。

给后续任务的接口：

- `HistoryNormalizer`：`Add` 直接作为 `ReadHistory` 的 `yield`，读取成功后调用 `Timeline()`。无正文返回 `agent.ErrHistoryEmpty`。工具关联有歧义（重复结果、未完成的 ID 被重用）返回 `agent.ErrHistoryUnreliable`，错误只含条目序号和类型。
- `HistoryTimeline`：`Messages`、`Markers`（压缩）为 model 类型，可直接交给 store。`Gaps`、`Summaries` 供预览和 07 保存。序号是原生历史中的位置，从 1 开始，写库时由 store 重新分配，`AfterSeq` 需随之换算。
- `HistoryBoundary`：不含正文的字符串，按原样保存，格式为「规则版本:条目数:摘要」。它不标识原生会话，须与原生绑定一起存。
- `HistoryTimeline.Since(boundary)`：返回边界之后的新增消息，以及边界之前、后来才收到结果或子 Agent 消息的 `Updated`。前缀不符、历史变短、规则版本不同分别返回 `ErrHistoryRewritten`、`ErrHistoryShortened`、`ErrHistoryRules`。

规则与取舍：

- 摘要覆盖类型、正文、思考、附件占位、计划、工具输入与结果、缺口、稳定 ID，以及所属工具调用的次序。不覆盖时间、轮次 ID、不稳定的 ID 和工具 ID 原文。工具输入忽略键顺序，以及值为 null、{}、[] 的字段。空字符串、0、false 仍算内容。改动规则须升 `historyRules`。
- 批次划分不影响结果。同一条消息的流式片段按 01 的约定由适配器合并，这里不猜测拼接。
- 缺结果的调用记为已中断。找不到调用的结果或子 Agent 消息挂到无名称的工具调用下，并记一个缺口。
- 不填写命令、文件提及、审批和原生线程字段。附件的 `File` 是不指向任何文件的占位名，格式合法，避免分叉会话时复制附件报错。

验收通过。

未验证与遗留：

- 未用真实 Claude、Codex、ACP 历史验证，仅有合成条目的测试。来源若在不同读取中增减思考内容，会判为改写。
- 来源未给时间时，消息时间为零值。07 或展示方需决定如何处理，否则引用中会显示公元 1 年。
- 附件占位沿用图片样式，点击会尝试打开不存在的文件，由 10 处理。
- 压缩摘要不是消息，现有 model 无处保存，由 07 决定是否落盘。

Codex 验收记录。 时间线与前缀测试通过。TestRefreshUnderWrites 首次遇到 Windows 文件占用，单测和全量复跑均通过。 提交前检查通过常规测试和 memprof，缺少 gcc，未运行竞态检测。
