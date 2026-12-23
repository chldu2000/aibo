# 02: 操作系统进程内存采样

**What to build:** 在同一时间轴查看 Windows 工作台主进程和 Go 运行时的内存变化。

**Blocked by:** 01 Go Runtime 内存采样

**Status:** ready-for-agent

- [x] 记录主进程 PID、Private Bytes 和 Working Set，按字节输出，排除外部 Agent。
- [x] 在 Windows 对同一 PID 与系统工具交叉核对，记录采样时差及指标口径。
- [x] 其他平台可构建并继续采集 Go 指标。访问失败或不支持时标记不可用并保留原因。
- [x] 覆盖成功、部分失败、连续采样后句柄释放，说明如何判读两个指标及其与 Go 堆的区别。

## 实现说明

- `procmem.go`、`procmem_windows.go`、`procmem_other.go`：
  - `Process{PID}` 探针输出 `proc_pid`、`proc_private_bytes`、`proc_working_set_bytes` 和 `proc_error` 四列。
  - Windows 上每次用 `OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION|SYNCHRONIZE)` 打开进程，调用 `K32GetProcessMemoryInfo`（`PROCESS_MEMORY_COUNTERS_EX` 的 `PrivateUsage` 和 `WorkingSetSize`），然后关闭句柄。
  - 只读主进程，外部 Agent 由 04 单独记录。
- 其他平台上两个值留空，`proc_error` 为 “process memory is read on Windows only”，Go 和工作台指标照常采集。打开进程失败时也一样，`proc_error` 记录系统给的原因。
- 交叉核对 `TestProcessMemoryMatchesGetProcess`：先读一次，再用 `Get-Process` 读同一个 PID，然后再读一次，要求在 4 MiB 以内一致，并记录耗时。2026-12-13 在本机上 `Get-Process` 用了 167 ms：
  - Private Bytes 49,983,488，我们前后两次读数为 49,799,168 到 50,049,024；
  - 工作集 11,554,816，我们的读数为 11,100,160 到 11,628,544。

  口径一致：`PrivateMemorySize64` 等于 `PrivateUsage`，`WorkingSet64` 等于 `WorkingSetSize`。
- 测试：
  - 成功读取（`TestProcessProbe`）；
  - 部分失败：读不到的 PID 留空、写明原因，Go 指标照常，运行仍是 complete（`TestProcessUnavailable`）；
  - 读 100 次后句柄数不增长（`TestProcessReadsReleaseHandles`）。
- 判读说明：`docs/memory-profiling.md` 的“主进程”一节。

### 验收记录（2026-12-13）

两轮均记录主进程私有内存和工作集。仅 Windows 实机验证。

### 未验证项与限制

- macOS 和 Linux 只做了交叉编译（`GOOS=darwin`、`GOOS=linux` 的 `go test -exec echo`），没有在那些平台上运行。
- 没有在权限受限的真实场景（例如以管理员身份运行的进程）中验证 `proc_error`，只用不存在的 PID 测了失败路径。
