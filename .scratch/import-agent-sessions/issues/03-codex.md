# 通过 app-server 分页读取 Codex 历史

Status: ready-for-agent
Blocked by: 01

## 实施范围

实现 thread/list、thread/read 和 thread/turns/list，显式请求完整条目。按工作区过滤，支持归档开关，排除子线程。仅在旧版完整性有证据时启用回退。

## 验收条件

- 契约测试涵盖 CLI 来源、跨页工具结果、重复游标、压缩和读取中断。核对多页恢复为原时间顺序，无遗漏或重复。
- 列表和读取均校验目录，读取不触发 thread/resume。真实脱敏工具样本核对 ID 与内容，序号不得单独作为去重依据。

依据[历史会话导入提案](../spec.md)。完成时在本文件记录实现、测试结果与未验证事项。

## Comments
