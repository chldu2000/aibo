# 实现 Claude Code 只读历史适配器

Status: resolved
Blocked by: 01, 02

## 实施范围

遵循 ADR 0016。按 CLAUDE_CONFIG_DIR 和工作区定位顶层 JSONL，流式读取，校验路径、cwd 与会话 ID。还原当前分支、并行工具和压缩保留段。

## 验收条件

- 运行 02 的契约样本，断链、循环和无法确定主线时拒绝导入。尾行未写完先重读，仍变化则暂缓。压缩缺口显式标出。
- 覆盖 Windows 与 macOS 目录编码、长路径、大记录、worktree、子 Agent 和路径越界。测试原文件不变，产品不依赖 SDK。

依据[历史会话导入提案](../spec.md)。完成时在本文件记录实现、测试结果与未验证事项。

## Comments

### 实现说明（2026-12-31）

代码都在 `internal/agent/claude/`，`Agent` 实现 `agent.HistoryProvider`，只用标准库，不启动进程。

- `transcript.go`：定位、列举和入口。按 `CLAUDE_CONFIG_DIR` 找到 `projects`，用 `os.Root` 打开，符号链接不能带出该目录。目录名按 UTF-16 单元编码，超过 200 个字符时只比较前缀。最终归属由首条非侧链消息的 `cwd` 决定，只比较文字，不访问日志中的路径。列表每页检查 `Limit` 份文件，只读到首条消息和末尾 64 KB，跳过的数量和原因写入诊断日志，不含正文。
- `transcript_scan.go`：流式扫描，内存里只留每行的关联信息、位置和摘要。尾行不完整或扫描期间文件变化时，隔 200 毫秒重读，共读三次，仍不稳定返回 `ErrHistoryChanging`。
- `transcript_tree.go`：从最后一条非侧链消息沿父链回溯，接回压缩保留段，再补回同一 `message.id` 的并行调用和结果。断链、循环、经过侧链、重复 ID、孤立或重复的工具结果，以及不认识的保留段结构，都返回 `ErrHistoryUnreliable`。
- `transcript_items.go`：按位置重读选中的行并分批交出，核对每行摘要，结束时再查文件是否变化。版本是主线各行的摘要，标题等旁支记录变化不影响它。压缩缺口用 `HistoryGapCompacted` 标出，摘要单列为 `HistoryCompaction`，认不出的条目用 `HistoryGapUnknown` 占位。

取舍：

- 补回的工具结果按调用顺序插入，父链上已有的不重排。这与 02 的样本一致，但 02 已说明样本分不清 SDK 用的是哪种规则。选它是因为主线换到另一个结果上继续时，顺序不变。
- 会话中途 `cd` 或进入 worktree 不影响归属，以开始时的目录为准。
- 列表不给没有标题的会话编造标题，只取 `custom-title` 和 `ai-title`。

### 复审修正：工具结果的来源（2026-12-31）

主链结果原先只按 `tool_use_id` 配对，重复的调用 ID 会覆盖旧调用。现在 `transcript_tree.go` 用调用所在的条目区分同名调用：

- 结果带 `sourceToolAssistantUUID` 时，来源必须存在，并且就是发出该调用的那一行，否则返回 `ErrHistoryUnreliable`。同一 `message.id` 的另一行也不算。
- 不带来源的记录仍按原规则配对。
- 前一次调用有结果后，ID 可以再次使用，与 06 的规则一致；还没有结果就再次使用则拒绝。
- 主链外的结果指向当前分支，却找不到对应调用或来源矛盾时，由忽略改为拒绝。明确属于其他分支的仍忽略。
- 同一调用在当前对话中有两个结果时拒绝。主链已有结果、另一个留在主链外时，仍以主链为准，因为回退后重来也会留下这种记录。
- `transcript_items.go`：计划的 ID 被其他工具再次使用时，不再漏掉后者的结果。

新增 `TestTranscriptResultSources` 和 `TestTranscriptPlanIDUsedAgain`，未改样本。修正后已通过 Claude 包测试。来源必须精确到行，这一点没有用真实日志核对，若有版本写法不同，会拒绝导入。

### 测试结果

测试在 `transcript_test.go` 和 `transcript_items_test.go`，用 02 的 `historyCases` 和 `matches` 核对全部样本，并比较读取前后的文件内容和修改时间。另覆盖两种平台的目录编码、长路径、5 MB 单行、worktree、子 Agent 文件、路径越界、符号链接、分页、读取中写入和取消。

验收命令为 `go test ./internal/agent/claude` 和 `scripts/check.sh`。

### 没有验证

- 没有读取真实日志。标题、`local_command`、`attachment`、`entrypoint`、`toolUseResult` 等字段，200 字符的截断长度，以及忽略的系统子类型，均凭对格式的了解编写，没有样本佐证。判断有误时，多数情况会多出缺口或拒绝导入，标题和来源则可能为空。
- `queued_command` 附件可能是运行中插入并已送达的消息。目前只显示缺口，不当作用户输入。
- 用户角色中的命令标签原样保留，由 06 决定如何呈现。被用户拒绝的工具调用只标为出错，没有设置 `Declined`。
- macOS 上工作区路径若为 NFD 形式，目录编码可能与 Claude Code 不同，会找不到会话。大小写不同的路径在 macOS 上视为不同目录。
- 没有在 macOS 上运行，没有测试 CLI 续聊。
- `claude.go` 的包注释仍写着只读取目标记录，超出本任务限定的文件范围，未修改。

Codex 验收记录。Claude 包和合成历史样本通过，包含来源冲突与重复工具 ID。 合并快照常规测试和 memprof 通过，缺少 gcc，未运行竞态检测。
