# 实现 Claude Code 只读历史适配器

Status: ready-for-agent
Blocked by: 01, 02

## 实施范围

遵循 ADR 0016。按 CLAUDE_CONFIG_DIR 和工作区定位顶层 JSONL，流式读取，校验路径、cwd 与会话 ID。还原当前分支、并行工具和压缩保留段。

## 验收条件

- 运行 02 的契约样本，断链、循环和无法确定主线时拒绝导入。尾行未写完先重读，仍变化则暂缓。压缩缺口显式标出。
- 覆盖 Windows 与 macOS 目录编码、长路径、大记录、worktree、子 Agent 和路径越界。测试原文件不变，产品不依赖 SDK。

依据[历史会话导入提案](../spec.md)。完成时在本文件记录实现、测试结果与未验证事项。

## Comments
