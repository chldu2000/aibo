# 02: 操作系统进程内存采样

**What to build:** 在同一时间轴查看 Windows 工作台主进程和 Go 运行时的内存变化。

**Blocked by:** 01 Go Runtime 内存采样

**Status:** ready-for-agent

- [ ] 记录主进程 PID、Private Bytes 和 Working Set，按字节输出，排除外部 Agent。
- [ ] 在 Windows 对同一 PID 与系统工具交叉核对，记录采样时差及指标口径。
- [ ] 其他平台可构建并继续采集 Go 指标。访问失败或不支持时标记不可用并保留原因。
- [ ] 覆盖成功、部分失败、连续采样后句柄释放，说明如何判读两个指标及其与 Go 堆的区别。
