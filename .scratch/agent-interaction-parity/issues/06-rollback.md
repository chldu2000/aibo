# 06: 回退会话与恢复文件

Status: ready-for-human

**What to build:** [规格](../spec.md)的 P2「回退会话与恢复文件」。

- [x] 从用户消息打开预览：列出会离开上下文的轮次、检查点可恢复的文件，优先提供分叉
- [x] 原地回退只在空闲、队列为空时执行；确认后写时间线标记，原消息和已有引用保留
- [x] Codex `thread/revert` 只回退上下文；不可用时精确分叉
- [x] Claude Code 原生检查点恢复文件：`dry_run` 预览、单独勾选、执行前重新核对
- [x] 没有检查点时不显示文件恢复，单独判断上下文能否回退
- [x] 上下文和文件的结果分开显示；没有全部完成时，之后排队的消息等用户继续
- [x] 中英文文案与界面测试
- [x] `store.go` 拆到 800 行以下
- [ ] 用真实 Claude Code 和 Codex 跑契约测试
- [ ] 抓取脱敏的真实协议样本，检查后放进 `testdata`

## 实现说明

取舍见 [ADR 0014](../../../docs/adr/0014-rollback-keeps-the-record.md)。

- `internal/agent/rollback.go`：两项可选能力，`Reverter`（原地回退上下文）和 `FileRewinder`（预览、恢复文件）。`Delivered.Checkpoint` 说明轮次开始时的检查点。
- `internal/agent/codex/revert.go`：`thread/revert` 带 `beforeTurnId`，再看线程剩下的最后一轮是不是目标轮（答复里没有就用 `thread/read`）。明确拒绝和结果未知分开返回。
- `internal/agent/claude/rewind.go`：非只读会话启动时设 `CLAUDE_CODE_ENABLE_SDK_FILE_CHECKPOINTING=true`，检查点就是用户消息的 uuid，用 `rewind_files` 控制请求预览和恢复。开启后由 Claude Code 自己保存文件副本。
- `internal/workbench/rollback.go`：预览、守卫、执行顺序和标记。先文件后上下文；回退期间不能发送、排队或压缩。
- `internal/workbench/rollback_files.go`：预览时记下每个文件的内容摘要、大小和修改时间，执行前重新预览并比较，不同就拒绝。恢复后再预览一次，仍有差异就报告为部分恢复。
- 「之后可能改过」的判断：这些轮次没有改过它的记录，或文件的修改时间晚于记录中的最后一次改动。
- 第 21 个迁移：轮次的检查点、标记的范围和文件数、会话下一次分叉的位置。
- `store.go` 拆出 `migrations.go`、`references.go`。

## 契约测试

会使用已登录的账号，两个 Agent 合计约 15 个很短的轮次。只改动和恢复测试自己在临时目录里创建的文件。

```powershell
$env:AIBO_CONTRACT = "1"
$env:AIBO_CONTRACT_CAPTURE = "$PWD\build\rollback"   # 可选，必须是绝对路径
go test ./internal/contract -run 'ContractRollBack|ContractRevert|ContractRewindFiles' -v -timeout 30m
```

| 测试 | 要证明的事 |
| --- | --- |
| `TestContractRollBack` | 两个 Agent 回退第二轮并重启后，只记得第一轮的暗号；消息仍在；回退首轮后上下文为空 |
| `TestContractRevert` | Codex 的 `thread/revert` 本身可用。被拒绝时跳过并写出原因，结果不明时失败 |
| `TestContractRewindFiles` | 预览不改文件；重启后检查点仍在；预览后改动文件会被拒绝；恢复改过和新建的文件；只恢复文件时上下文不变 |

抓取规则与 [05](05-side-and-fork.md) 相同。新增保留 `user_message_id`、`beforeTurnId`（匿名编号）、`dry_run`、`canRewind`、行数、`skippedLinks` 和 `historyMode`；`filesChanged` 只留文件个数。拒绝的原因不写进样本，看测试输出。

## 真实 Agent 验收

2026-12-31，TestContractRollBack 在 Codex CLI 0.180.0 和 Claude Code 2.1.358 上通过。TestContractRevert 验证 Codex 接受 thread/revert 并发出 thread/reverted。Claude Code 通过分叉回退上下文，TestContractRewindFiles 验证了文件预览和恢复。Codex 无原生文件检查点，按预期跳过文件恢复。脱敏样本见 internal/contract/testdata/rollback。
- 界面经过自动测试，未人工目测。

## 已知限制

- 文件恢复只覆盖 Claude Code 用自带编辑工具改过的文件，不含命令造成的改动。Codex 和 ACP 没有文件恢复。
- 以分叉方式回退后，更早轮次的检查点不能再用；分叉出的会话也没有原会话的检查点。升级前的轮次没有检查点。
- 「之后可能改过」是推断：最后一次记录的改动之前，被其他程序改过的内容不会标出。核对预览与真正恢复之间仍有极短的间隔。
- 目标轮次之后压缩过上下文，就不能回退上下文。ACP Agent 只能回退到首条消息之前，即清空上下文。
- 「整个会话」的引用仍包含被回退的消息。
- 有待发消息时要先清空队列才能原地回退；分叉不受影响。
