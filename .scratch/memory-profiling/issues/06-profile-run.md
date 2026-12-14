# 06: 一键启动与测试阶段标记

**What to build:** 开发者通过一条 PowerShell 命令启动独立的分析实例，标记操作阶段并归档本轮数据。

**Blocked by:** 01 Go Runtime 内存采样、05 堆快照采集与差异分析

**Status:** ready-for-agent

- [x] 每轮使用独立测试数据和输出目录，不读写用户会话或覆盖既有结果。启动前处理诊断端口冲突，避免连接其他实例。
- [x] 可标记阶段、按需抓取命名快照并选择 GC。阶段、采样和快照共享运行标识和时间轴。
- [x] 结束时归档 CSV、元数据、阶段记录和已生成的快照。中断时保留可用数据，标记未完成，仅清理本轮启动的资源。
- [x] 测试正常运行、端口冲突、快照失败和用户中断，提供从启动到归档的完整示例。

## 实现说明

- `scripts/memprof.ps1`（兼容 Windows PowerShell 5.1，纯 ASCII）依次完成：
  - 新建运行目录 `build/memprof/<运行标识>[-名字]`，已存在就拒绝；
  - 构建分析版 aibo 和 `aibo-memprof`，放进 `bin/`；
  - 以独立的 `data/` 作为 `AIBO_DATA_DIR` 启动 aibo，环境变量在结束时还原。启动方式是隐藏启动（验收修正）：`ProcessStartInfo`，`UseShellExecute=false`、`CreateNoWindow=true`，标准输入关闭，标准输出和标准错误重定向到内存，异步读完，避免管道写满；
  - 等待 `endpoint.json`，并核对运行标识和 PID，`/memprof/info` 也核对一次，不一致就中止；
  - 接受交互命令（`p` 标记阶段、`s` 快照、`sg` 先 GC 再快照、`q` 退出），或 `-Commands` 非交互执行；
  - 请 aibo 正常退出（`/memprof/quit`），写 `run.json`、`report.html`，把除 `bin/`、`data/`、`logs/` 和任何 `.log` 以外的结果打包成 zip。
- 输出不落盘（验收修正）：
  - 之前的版本把标准输出和标准错误写成 `aibo.stdout.log` 和 `aibo.stderr.log`，并打进了 zip。
  - 现在标准输出直接丢弃。标准错误只在运行不完整时写到 `logs/aibo.stderr.log`，用来查原因，永远不归档。
- `run.json` 的计数（验收修正）：
  - 之前只有脚本自己发出的命令会计数，所以场景运行里明明有 5 个快照，`run.json` 仍写 0。
  - 现在结束时从 `phases.csv` 统计：`phases` 是 `mark` 加 `start` 的行数，`snapshots` 是 `snapshot` 的行数，`snapshot_failures` 是名字以 `snapshot ` 开头的 `fail` 行数。
  - 脚本自己另记 `requests_failed`，即被拒绝或没有响应的快照命令。名字不合法时会被拒绝，这种不会写进时间轴。
- 端口冲突：用 `-Port` 指定端口时，先在本机试着绑定，被占用就直接失败，不启动 aibo，也不去连那个端口。默认端口为 0，由 aibo 自选空闲端口，并把实际地址写进 `endpoint.json`。aibo 自己绑定失败时同样拒绝启动，在 `phases.csv` 里记一条 `fail listen`，以退出码 2 结束。
- 同一时间轴：阶段和快照都由 aibo 进程内的采样器记录（`Sampler.Mark` 会同时采一个样本），快照也由进程内写入（`TakeSnapshot`），所以运行标识和时间轴一致。快照失败只给出警告，计入 `run.json` 的 `snapshot_failures`，同时记一条 `fail` 阶段，运行继续。
- 中断（Ctrl+C）或出错时进入 `finally`：
  - 先请本轮的 aibo 正常退出，不行就只结束它的进程树（`taskkill /T /PID <本轮的 PID>`）；
  - 保留已采到的数据，`run.json` 写 `incomplete` 和原因，同样归档。
- 分析构建在设置了 `AIBO_MEMPROF_DIR` 和 `AIBO_DATA_DIR` 时跳过单实例锁（`isolatedProfile`），可以和你自己的 aibo 并排运行；数据目录锁照旧。
- 测试 `internal/memprof/script_windows_test.go`：用测试二进制扮演 aibo（`AIBO_MEMPROF_FAKEAPP`，接线与 `cmd/aibo` 相同，都走 `memprof.Launch`），真实运行脚本，覆盖：
  假应用启动时会向标准输出和标准错误各写一行标记文本（`fakeOutput`）。

  - 正常运行：阶段、两个快照、归档内容、进程已退出。只有登记的子进程算 Agent。没有 `logs/`，运行目录里除 `logs/` 外没有任何文件含标记文本，归档里没有日志；
  - 应用自己标记（`TestScriptSelfMarked`，模拟场景运行）：脚本只发 `wait` 和 `quit`，`run.json` 仍得到 2 个阶段和 2 个快照；
  - 端口冲突：状态为 failed，没有启动任何进程；
  - 快照失败：有警告、记了 fail 阶段，`snapshot_failures` 和 `requests_failed` 都是 1，运行继续；
  - 中断：状态为 incomplete，数据保留并归档，进程已结束，`logs/aibo.stderr.log` 含标准错误，但不在归档里。

  另外 `server_test.go` 测了监听本身。完整示例见 `docs/memory-profiling.md` 的“一键运行与阶段标记”。

### 验收记录（2026-12-13）

真实运行脚本完成构建、采样、退出和归档。修复后两轮摘要均为 7 个阶段、5 个快照，与实际文件一致。ZIP 均未包含日志、数据目录或二进制。

### 未验证项与限制

- 真正的 Ctrl+C 没有测，测试用 `interrupt` 命令抛异常来模拟。两者都会执行 `finally`，但 Ctrl+C 不经过 `catch`，所以原因会写成 “interrupted”。
- 交互模式（`Read-Host`）没有自动化测试。
- 隐藏启动没有在真实的分析版 aibo 上看过。测试只确认它能启动、退出，并能读回退出码和标准错误，没有检查是否真的没有弹出窗口。
- 用户自己用 `p` 标记一个以 `snapshot ` 开头的阶段，又标成 `fail` 时，它会被算作快照失败。这只能通过 HTTP 直接发 `kind=fail` 做到，脚本命令做不到。
