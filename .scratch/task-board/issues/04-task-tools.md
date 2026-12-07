# 被委派会话的看板工具长什么样

Type: grilling
Label: wayfinder:grilling
Status: open
Blocked by: 01

## Question

给被委派会话的 MCP 工具具体有哪些、各自的参数与返回：读任务、把状态改到待审、追加进度说明。工具怎样知道"自己的任务"是哪个（随会话的 MCP 参数绑定，还是靠第一条消息里的任务 ID）；进度说明存在哪、在看板和会话里怎样显示；Agent 试图越权（改别的任务、改到完成）时返回什么。对照现有 `internal/mcpserver` 里会话引用工具的做法。
