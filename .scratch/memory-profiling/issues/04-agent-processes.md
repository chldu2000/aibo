# 04: Agent 子进程内存跟踪

**What to build:** 开发者可分别查看工作台及其启动的外部 Agent 的内存和生命周期。

**Blocked by:** 02 操作系统进程内存采样

**Status:** ready-for-agent

- [x] Windows 下按 Agent 实例记录 PID、启动和退出时间、私有内存及工作集，可与主进程采样对齐。
- [x] 说明派生进程覆盖范围，避免重复计数、PID 复用误归属及混入其他应用的同名进程。
- [x] 进程退出后释放跟踪资源。权限不足或短命进程漏采时标记缺失，主进程采样继续。不记录命令行或环境变量。
- [x] 用可控子进程测试并发启动、退出、异常终止与 PID 复用，说明如何查看各进程占用。

## 实现说明

- `internal/memprof/agents.go`、`agents_windows.go`、`agents_other.go`：`Agents` 是采样器的一张表，写入 `agents.csv`。它和 `samples.csv` 共用 `run_id`、`seq`、`time` 和 `elapsed_ms`，可以按 `seq` 对齐。
- Agent 进程靠登记确认（验收修正）：
  - 最初的版本把 aibo 的每个子进程都当作 Agent。真实的场景运行里，`conhost.exe` 因此被算成了 Agent，用的还是假 Agent。
  - 现在只有适配器登记的进程才算根。`internal/agent/observe.go` 提供 `ObserveProcesses` 和 `ProcessStarted`。ACP（`transport.go` 的 `launch`）、Claude（会话进程和探测进程）、Codex（app-server）在 `cmd.Start()` 成功后调用 `ProcessStarted`。
  - `cmd/aibo` 只在采样启动后设置观察者，转给 `Agents.Register`，并在 `stopProfiling` 里先清空观察者，再停止采样。普通启动没有观察者，`ProcessStarted` 只做一次原子读取和空指针检查。
  - `Register` 立即打开进程并读取创建时间。这时适配器还没有 `Wait`，PID 不会被复用。打不开就在下一次采样时写一行 `denied` 或 `gone`。`Close` 之后的登记会被忽略。
  - 后代只从已跟踪的进程收养，不从 aibo 自身收养。aibo 启动的其他进程（控制台宿主、git、文件监视等）及其子进程都不会出现。没有登记任何 Agent 时，不列举进程，也不打开任何句柄。
  - 新增最后一列 `agent`，是登记时的 Agent 类型，后代沿用它。根进程的 `image` 和 `ppid` 在第一次列举到它时补上。报告的 Agent 表增加了 Agent 列。
- 每次采样用 `CreateToolhelp32Snapshot` 列出进程，按父进程 ID 找出已跟踪进程的所有后代（不按名字匹配）：
  - `root_pid` 是登记的那个进程，即一个 Agent 实例；`depth` 表示层级。
  - 只收养在父进程之后创建、且（父进程已退出时）在父进程退出之前创建的进程，避免把 PID 复用后的新进程算进来。
  - 跟踪期间持有进程句柄，系统因此不会把这个 PID 分给别的进程。
  - 退出后用 `GetProcessTimes` 和 `GetExitCodeProcess` 记下最后一行（`exited`，带退出时间和退出码），然后关闭句柄、移出跟踪表。
  - 打不开的进程记为 `denied`，列出后就消失的记为 `gone`，各只记一次；它们的子进程跟踪不到。列举失败时写一行 `unavailable`。
  - 只记可执行文件名，不记命令行和环境变量。
- 每个进程的 `private_bytes` 是它自己的提交量，相加不会重复计数。工作集含共享页，相加偏大（文档和报告里都有说明）。两次采样之间启动又退出的进程看不到，这一点写进了文档。
- 测试：
  - 模拟进程表（`agents_test.go`）：
    - 登记的根和多层后代，`agent` 列正确；
    - aibo 自己未登记的子进程（`conhost.exe`、`git.exe` 及其子进程）和别的应用里同名的进程都不算；
    - 没有登记任何 Agent 时不列举进程、不打开句柄（`TestAgentsNoneRegistered`）；
    - 退出后释放句柄（句柄计数归零），`Close` 之后的登记被忽略；
    - PID 复用：创建早于根的旧 PPID，以及退出后复用；父进程退出前后创建的子进程；
    - 登记时打不开或已退出，后代权限不足，列出后消失，列举失败。
  - 真实子进程（`agents_windows_test.go`，测试二进制作为可控子进程）：并发启动并登记 4 个，分别是正常退出、退出码 3、带一个孙进程、被结束。另启动一个未登记、带孙进程的子进程。检查登记的每个都被采到、退出码正确、孙进程的 root 和 depth 正确，未登记的进程从未出现，最后不再跟踪任何进程，继续采样句柄不增长。
  - `internal/agent/observe_test.go`：没有观察者、进程未启动、清空观察者时都不通知。
  - 脚本测试（`script_windows_test.go` 的 `TestScriptRun`）：假应用启动一个登记的子进程和一个未登记的，`agents.csv` 里只有登记的那一个，`agent=fake`。
- 查看方法：报告里的 “Agent processes” 表，或者 `docs/memory-profiling.md` 里的 PowerShell 示例。

### 验收记录（2026-12-13）

修复后两轮假 Agent 的 agents.csv 均仅含表头，未再误计 conhost.exe。

### 未验证项与限制

- 没有用真实的 Claude Code、Codex 或 ACP Agent 运行过，只用了可控的子进程。真实 Agent 的进程树（例如 Node 再启动的 shell）应当同样被覆盖，但没有实测。登记钩子在三个适配器里的调用点只经过了它们现有测试的编译和运行，没有专门断言每个调用点都会通知。
- Agent 自己脱离父子关系启动的进程（例如经由服务或 `start` 另起一棵进程树）不会被跟踪。这是按祖先关系收养的已知限制。
- 根进程登记后、第一次采样前就退出时，它的 `image` 为空。
- 权限不足（`denied`）只在模拟进程表里测过。
