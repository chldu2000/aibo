# 01: Go Runtime 内存采样

**What to build:** 开发者按需开启跨平台采样，获得可追溯的 Go 内存时间序列。

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] 默认关闭，无周期任务、文件写入或诊断监听。启用后默认每 5 秒采样，间隔可配置，常规采样不强制 GC。
- [ ] CSV 按时间记录 HeapAlloc、HeapInuse、HeapIdle、HeapReleased、Sys、StackInuse、NumGC 和 goroutine 数，注明字节单位，缺失值留空。
- [ ] 记录运行标识、时间戳、启动后耗时、构建版本、平台、格式版本及采样配置，允许扩展可选指标。
- [ ] 流式写入，缓冲有界，慢磁盘不阻塞 UI，丢样或写入失败可见，正常退出刷新数据。
- [ ] 测试默认关闭、非法间隔、连续采样、写入失败与退出，说明如何读取 CSV。
