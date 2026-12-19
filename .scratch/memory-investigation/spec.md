# aibo 内存占用调查

## 要回答的问题

- 空窗口的私有提交量主要在哪一步增加？交互运行 `20261214-170512-b22b11` 第 12 号样本中，Private Bytes 约 142 MiB，Go Sys 约 18.8 MiB。以 Private Bytes − (Sys − HeapReleased) 粗估的差额约 129 MiB，不能据此归因于图形驱动。
- 大文本排版的成本来自最终布局、流式更新还是跨视图保留？标准运行 `20261212-190213-7f3506-accept2` 空闲 30 秒并 GC 后，pprof 估计存活堆 84.52 MiB，其中 MyGO System.paragraph 直接分配 48.37 MiB，含 Glyph 数组 46.53 MiB。该函数从切换结束的 4.94 MiB 增至流式结束的 44.57 MiB，需独立复现。两次运行的数据不可相加。

## 共同约定

复用[内存分析工具](../../docs/memory-profiling.md)，遵守 [ADR 0013](../../docs/adr/0013-memory-profiling-is-opt-in-twice.md)。本轮只建立证据和基线，保持产品渲染、缓存策略和普通构建不变。

- 每组独立进程、独立临时数据、固定输入，不接入真实 Agent。仅操作本次启动且核验过的实例。超时保留失败记录，清理本次实例，不覆盖既有结果。
- 记录构建、MyGO 版本、平台、实验参数、采样间隔、GC 策略和阶段。默认三次独立重复。区分进程私有提交、工作集、Go Sys、已归还堆、HeapAlloc 和 pprof 采样估计。主进程与子进程分列。
- 每项交付可复跑命令、测试和实测记录。原始产物留在 build 下。保留失败和采样误差说明，避免把相关性写成已证实的因果关系。

## 任务

- [01 拆分空窗口启动开销](issues/01-window-baseline.md)
- [02 统计 Windows 虚拟内存区域](issues/02-windows-regions.md)
- [03 检查窗口缩放与缓冲区回收](issues/03-resize.md)
- [04 对照 MyGO 与 aibo 的文本排版成本](issues/04-text-isolation.md)
- [05 隔离流式追加频率对排版的影响](issues/05-streaming.md)
- [06 验证切换和关闭会话后的排版保留](issues/06-retention.md)
- [07 一键运行调查并生成可复查的基线](issues/07-investigation-report.md)

01、02、04 可独立开始。优先取得空窗口和纯文本对照，再根据结果决定是否另开 aibo 或 MyGO 优化任务。
