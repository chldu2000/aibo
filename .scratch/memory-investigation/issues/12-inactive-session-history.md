# 12 卸载非活跃会话的消息缓存

Status: resolved

Blocked by: 11 (resolved)

- [x] 按最后一个窗口离开的时间排序，保留最近五个候选会话，离开至少五分钟才允许卸载。
- [x] 在切换、关闭窗口或任务结束时检查，保护隐藏窗口、未完成任务、审批和未可靠保存的消息。
- [x] 释放 Workbench 和 Shell 消息引用，保留草稿、附件、列表状态、未读标记和连接。侧栏预览不加载整段历史。
- [x] 验证重新读取及续聊，复测 50 和 100 个会话。

## Comments

见[调查文档](../../../docs/memory-investigation.md)。50 和 100 会话的实验目录分别为 build/memprof-investigation 下的 retention-344492d923254f99a300e2433311394c 和 retention-1b1ad0cea2354044906da1e80a756143。两轮共 308 张快照通过缓存计数校验。未引入周期扫描或强制 GC 策略。
