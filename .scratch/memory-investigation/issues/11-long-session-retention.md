# 11 连续切换 50 和 100 个不同长会话

Status: resolved

Blocked by: 10 (resolved)

- [x] 两个独立进程各跑三轮，每轮打开同一批长会话，回到空会话后静置 30 秒。
- [x] 逐张核对加载会话数、消息数、正文和其他内容分类。
- [x] 区分首次加载与重复访问，比较堆、字形数据、进程私有内存和工作集。

## Comments

使用提交 `8338167` 的 memprof 构建。实验只读取合成数据，不触碰用户会话。

见[调查记录](../../../docs/memory-investigation.md)。50 和 100 会话的 runs.csv 分别位于 build/memprof-investigation 下的 retention-8266502be74f4967b0f13577cc635ad4 和 retention-058efd7096174be7bf30b8bc9ba18bcb。新增会话时堆增长接近正文大小，重访时未见同等增长。建议验证同时释放 Workbench 和 Shell 的非活跃消息引用能节省多少内存。
