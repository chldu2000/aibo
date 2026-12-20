# 08 Workbench 流式消息基准

Status: resolved

- [x] 通过 fake Agent、真实 Workbench 和隔离 SQLite 测量正文、思考和工具输出。
- [x] 同一份 200 KiB 中文 Markdown 分成 20、400、1600 次增量，校验订阅收到的最终内容。
- [x] 记录每轮分配量、分配次数、耗时，说明与窗口探针的区别。

## Comments

已运行 BenchmarkWorkbenchStream，结果见[调查文档](../../../docs/memory-investigation.md)。优化前正文 1600 次增量累计分配 162.76 MiB。
