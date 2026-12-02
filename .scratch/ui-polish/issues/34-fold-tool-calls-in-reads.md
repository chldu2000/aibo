# 34: 读取引用时默认省略工具调用

Status: resolved

**What to build:** 接收方用 `read_reference` 读引用时，默认读到的是对话；工具调用只留一行占位，需要时再读结果。

现状：每次工具调用都写成“工具名、参数、结果”，每条最多约 2k token。工具调用多的范围里，结论要翻好几页才读得到。

- [x] `read_reference`、`search_reference` 加 `include_tools`，默认 false
- [x] 连续的工具调用合成一项占位：序号范围、每次调用一行（工具名、参数摘要、出错/中断/子代理标注），最多 20 行
- [x] `read_message` 照旧完整返回
- [x] 页尾的下一页调用带上本页用过的参数
- [x] ADR 0011，回填规格

## 决定（2026-12-02）

- 占位行里写工具名和参数摘要，不只写“省略了 N 次”。

## 实现说明

- `internal/refs/tools.go`（新文件）：
  - `runEnd` 找出一串连续工具调用的结尾；
  - `foldedTools` 画占位项，`toolLine` 画其中一行；
  - `readArgs` 拼出下一页调用要带的参数。
- `internal/refs/read.go`：`ReadPage` 一次取一项，这一项是一条消息，或者折叠后的一串工具调用；分页时不拆开一项。`read_message` 的翻页提示也带上 `include_thinking`。
- `internal/refs/search.go`：不带 `include_tools` 时跳过工具调用，没有命中时提示可以加这个参数。
  - 翻页提示带上 `ref_id`、`regex` 和两个 include 参数。
  - 顺手修了一个原有的问题：之前不带 `ref_id`，按单个引用搜索时，第二页会变成搜索全部引用。
- `internal/mcpserver`：两个参数的说明，和 `read_reference` 的工具说明。
- `internal/workbench/references.go`：把参数传给 `refs`。
- **测试**
  - `TestToolCallsThinkingPlansAndSubagents` 改为两部分：默认是折叠的读取和搜索，加参数后是完整内容；另外检查 `read_message` 读某次工具调用时内容完整。
  - 新增 `TestFoldedToolRuns`：25 次连续调用折成一项，最多列 20 行，出错有标注，一项超过一页的预算也整块显示，下一页的 cursor 落在回复上；翻页提示带着参数。
  - `TestSearchPagesAndThinking` 加了一项检查：翻页提示带上 `ref_id`、`regex`、`include_tools`。

## 没有验证

- 没有跑契约测试（`AIBO_CONTRACT=1`），也就没有验证真实的 Claude Code、Codex 看到占位后，会不会主动加 `include_tools` 或调用 `read_message`。
- 已经发出的引用，下次读取时也按新的默认方式省略工具调用。
