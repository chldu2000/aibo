# 0016：用 Go 只读解析 Claude Code 本机历史

**Status:** accepted

## Context

[ADR 0001](0001-drive-the-agents-own-clis.md) 规定通过本机 CLI 接入 Agent。导入外部会话时，aibo 需要在发送消息前列举会话、读取正文并核对工作区。Claude Code 2.1.358 的命令行和已验证的 control 请求无法覆盖普通历史的结构化查询。

官方 TypeScript Agent SDK 可以直接读取本机 JSONL。Go 原型在七组合成样本上选出的消息 UUID 和顺序与 SDK 一致，包括分叉、侧链和压缩边界。两者在断链时都可能只返回最后一条消息。详见[验证记录](../../.scratch/import-agent-sessions/spec.md)。

## Decision

仅为 Claude Code 的历史发现、预览、导入和增量补导开放只读例外。由 Go 适配器读取当前工作区对应的主会话 JSONL，校验路径归属、工作目录和会话 ID，按消息 UUID 和父链还原当前分支。不得读取凭据、修改原生存储或执行历史中的操作。

发送和恢复仍由用户安装的 Claude Code CLI 负责。官方 SDK 仅用于开发期对照，产品无需引入 Node.js。Codex 和 ACP 继续使用各自的协议读取历史。

## Consequences

适配器承担文件格式变化的兼容成本。用真实脱敏样本和契约测试验证支持的版本。无法确认主线时停止导入，已知压缩缺口须向用户说明。补导时无法确认原有历史与当前分支的前缀一致，就保留本地记录并停止追加。
