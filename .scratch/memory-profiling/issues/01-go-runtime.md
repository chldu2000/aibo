# 01: Go Runtime 内存采样

**What to build:** 开发者按需开启跨平台采样，获得可追溯的 Go 内存时间序列。

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [x] 默认关闭，无周期任务、文件写入或诊断监听。启用后默认每 5 秒采样，间隔可配置，常规采样不强制 GC。
- [x] CSV 按时间记录 HeapAlloc、HeapInuse、HeapIdle、HeapReleased、Sys、StackInuse、NumGC 和 goroutine 数，注明字节单位，缺失值留空。
- [x] 记录运行标识、时间戳、启动后耗时、构建版本、平台、格式版本及采样配置，允许扩展可选指标。
- [x] 流式写入，缓冲有界，慢磁盘不阻塞 UI，丢样或写入失败可见，正常退出刷新数据。
- [x] 测试默认关闭、非法间隔、连续采样、写入失败与退出，说明如何读取 CSV。

## 实现说明

- 新包 `internal/memprof`（archtest 里不依赖任何内部包），由 `cmd/aibo/memprof.go` 接线。`AIBO_MEMPROF_DIR` 不设时 `memprof.Launch` 直接返回 nil，所以默认不起 goroutine、不写文件、不监听。`AIBO_MEMPROF_INTERVAL` 用 Go 时长写法，范围 100ms 到 1h，默认 5s。配置非法时 aibo 打印原因并以退出码 2 结束。
- `config.go`、`sampler.go`、`gomem.go`、`meta.go`、`phases.go`、`load.go`：
  - 采样在独立的 goroutine 里，写盘在另一个 goroutine，中间是有界通道（默认 64）。通道满时丢弃新样本并计数。
  - 每行写完立即刷新。`Stop` 时补采最后一个样本，等写完再关闭文件，然后把最终状态（`complete` 或 `partial`）、计数和第一个错误写进 `meta.json`。
  - `ReadMemStats` 只读，不触发 GC。
- 可选指标通过 `Probe`（加列）和 `Table`（单独的 CSV 文件）扩展，读取时按列名取值。`meta.json` 记录每一列的单位、`format_version`、构建（`debug.ReadBuildInfo` 里的 VCS 修订、是否有未提交改动、构建标签）、平台和采样配置。“启动后耗时”从包初始化的时刻算起，非常接近进程启动。
- 丢样和写入失败在三处可见：第一次发生时写到标准错误（`OnError`），`samples.csv` 的 `dropped` 列，以及 `meta.json` 的 `dropped`、`write_failures`、`first_error` 和 `status`。
- 测试 `sampler_test.go`：
  - 关闭状态和非法间隔；
  - 连续采样（序号、时间单调递增、缺值留空、单位）；
  - 同一目录不允许第二次运行；
  - 阶段与样本对齐；
  - 写入失败（第二行起出错）；
  - 慢盘（写入阻塞时标记阶段不被卡住，丢样数加写入数等于总数）；
  - `Stop` 后全部落盘；
  - 没有正常停止时标记为 incomplete。
- 用法：`docs/memory-profiling.md` 的“开关”和“读 CSV”。

### 验收记录（2026-12-13）

完整 scripts/check.sh 通过，含静态检查、普通和分析构建测试及仓库指定包的竞态检测。修订版两轮各产生 64 个采样点。尚未长时间观察 UI 响应。
