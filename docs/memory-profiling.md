# 内存分析

要拆分空窗口、Windows 内存区域及文本排版开销，见[内存对照实验](memory-investigation.md)。

给开发者看 aibo 用了多少内存、用在哪里、两个版本之间有没有变多。所有功能默认关闭；开启方式和取舍见 [ADR 0013](adr/0013-memory-profiling-is-opt-in-twice.md)。代码在 `internal/memprof`，接线在 `cmd/aibo/memprof.go`、`cmd/aibo/heap_profile.go`（分析构建）和 `cmd/aibo-memprof`（命令行工具）。

## 最快的用法

在仓库根目录用 PowerShell：

```powershell
# 交互：启动独立的分析实例，边操作边标记，q 退出并归档
powershell -File scripts/memprof.ps1

# 标准化场景：固定数据 + 假 Agent，自动跑完并归档
powershell -File scripts/memprof.ps1 -Scenario all -Name baseline

# 与基线比较
go run ./cmd/aibo-memprof compare build/memprof/<基线运行> build/memprof/<候选运行>
```

每次运行一个新目录：`build/memprof/<运行标识>[-名字]/`，已存在就拒绝，绝不覆盖。数据目录是其中的 `data/`，不读写用户自己的会话。

## 开关

| 环境变量 | 作用 | 默认 |
|---|---|---|
| `AIBO_MEMPROF_DIR` | 采样输出目录。不设则完全关闭：不起周期任务，不写文件，不监听 | 不设 |
| `AIBO_MEMPROF_INTERVAL` | 采样间隔，Go 时长写法（`5s`、`500ms`），100ms 到 1h | `5s` |
| `AIBO_MEMPROF_RUN` | 运行标识 | 按时间生成 |
| `AIBO_MEMPROF_ADDR` | 诊断监听地址，只能是回环地址；`127.0.0.1:0` 自选空闲端口。只有分析构建（`-tags memprof`）认 | 不设 |
| `AIBO_MEMPROF_SCENARIO` | 分析构建运行的场景：`all`，或逗号分隔的名字 | 不设 |
| `AIBO_MEMPROF_GC` | 场景的 GC 策略：`snapshot` 或 `none` | `snapshot` |

间隔不合法、目录里已有一次运行、普通构建设了 `AIBO_MEMPROF_ADDR`、端口被占用时，aibo 在标准错误输出原因并以退出码 2 结束，不会带着残缺的配置运行。

普通构建也能采样（例如排查发布版）：

```powershell
$env:AIBO_MEMPROF_DIR = "$PWD\build\memprof\manual-1"; $env:AIBO_MEMPROF_INTERVAL = "2s"
build\windows-amd64\aibo.exe
```

## 运行目录里的文件

| 文件 | 内容 |
|---|---|
| `meta.json` | 格式版本、运行标识、PID、进程启动时间、构建（版本、修订、是否有未提交改动、Go 版本、构建标签）、平台、采样配置、所有列和单位，以及结束状态和计数 |
| `samples.csv` | 每个采样点一行：Go 运行时、主进程、工作台 |
| `agents.csv` | 每个采样点里每个 Agent 进程一行 |
| `phases.csv` | 阶段标记、快照、失败 |
| `snapshots/NNN-名字.pb.gz` 和 `.json` | 堆快照和它的元数据 |
| `scenarios.json` | 场景版本、固定参数、GC 策略和每个场景的结果 |
| `endpoint.json` | 诊断监听的地址、运行标识和 PID |
| `run.json`、`report.html`、`<目录名>.zip` | 脚本写的运行状态、报告和归档 |

`meta.json` 的 `status`：`running` 表示还在跑，或者进程没有正常停下（报告里显示为 incomplete）；`complete` 表示每个样本都写进去了；`partial` 表示有丢样或写入失败，`dropped`、`write_failures` 和 `first_error` 说明原因。

### 读 CSV

- 前几列是 `run_id`、`seq`（采样序号，从 0 开始）、`time`（UTC，RFC 3339）和 `elapsed_ms`（距进程启动的毫秒数）。`samples.csv` 还有 `dropped`，表示这一行之前累计丢了几个样本。
- 数值都是整数；单位写在 `meta.json` 的 `columns` 里（`bytes`、`count`、`id`、`text`），列名以 `_bytes` 结尾的是字节。
- **取不到的值留空**，不写 0。
- 按列名取值，不按位置：以后会加列，`format_version` 只在列的含义改变或删除列时才变。
- 阶段标记会立即多采一个样本。`phases.csv` 的 `sample_seq` 就是这个样本在 `samples.csv` 里的 `seq`，`agents.csv` 的 `seq` 也一样，这样三者共用同一条时间轴。

```powershell
$s = Import-Csv build\memprof\<运行>\samples.csv
$s | Select-Object elapsed_ms, go_heap_inuse_bytes, proc_private_bytes | Format-Table
```

Go 里用 `memprof.LoadRun(dir)`。

采样在独立的 goroutine 里进行，写盘在另一个 goroutine，中间是有界队列（64 个样本）。磁盘慢到队列满时，新样本被丢弃并计数，界面不会因此卡住。丢样和写入失败会写到标准错误（只报第一次），并记进 `meta.json` 和 `dropped` 列。每行写完立即刷新到磁盘；正常退出时再采最后一个样本，然后关闭文件。

## 指标口径

### Go 运行时（`go_*`）

来自 `runtime.ReadMemStats`。它会短暂停住所有 goroutine（微秒级），但**常规采样从不强制 GC**。

| 列 | 含义 |
|---|---|
| `go_heap_alloc_bytes` | 堆上的对象，包括已经不可达、还没清扫的 |
| `go_heap_inuse_bytes` | 至少有一个对象的堆 span |
| `go_heap_idle_bytes` | 没有对象的 span，包括已还给系统的 |
| `go_heap_released_bytes` | 已还给系统的空闲 span |
| `go_sys_bytes` | 运行时向系统要的全部内存（堆、栈、元数据），是 Go 能解释的上限 |
| `go_stack_inuse_bytes` | goroutine 栈 |
| `go_num_gc` | 已完成的 GC 次数（计数） |
| `go_goroutines` | goroutine 数（计数） |

### 主进程（`proc_*`）

Windows 上由 `GetProcessMemoryInfo` 读取，单位为字节，口径与系统工具相同：

- `proc_private_bytes`：提交量，只属于本进程的内存，在内存里或在页面文件里都算。对应任务管理器的“提交大小”和 `Get-Process` 的 `PrivateMemorySize64`。看泄漏主要看它。
- `proc_working_set_bytes`：此刻驻留在物理内存里的部分，**包括与其他进程共享的页**（DLL、字体）。系统内存紧张时会修剪它，所以它下降不代表释放了内存。对应 `WorkingSet64`。

和 Go 堆的区别：`proc_private_bytes` 通常比 `go_sys_bytes` 大。差额是 Go 以外的分配：系统 DLL、图形驱动、MyGO 的原生缓冲区、SQLite 的页缓存。Go 堆收缩后，运行时要等 scavenger 把页还给系统（`go_heap_released_bytes` 增加），Private Bytes 才会下降。

交叉核对（`TestProcessMemoryMatchesGetProcess`）：先读一次，再让 `Get-Process` 读同一个 PID，然后再读一次。2026-12-13 在本机上 `Get-Process` 用了 167 ms，它报的 Private Bytes 49,983,488 落在我们前后两次读数（49,799,168 到 50,049,024）之间，工作集也一样。两次读数的差异来自这段时间里测试进程自己的分配。

其他平台没有这两项，值留空，`proc_error` 写明原因；Go 和工作台的指标照常采集。打开进程失败（例如权限不足）时同样处理。

### 工作台（`wb_*`）

| 列 | 含义 |
|---|---|
| `wb_sessions_loaded` | 消息已在内存里的会话数（打开过的，或本次新建的）。每个会话按 ID 只算一次，反复切换不会重复计数 |
| `wb_messages` | 这些会话的顶层消息数。子 Agent 的消息在调用它的工具调用里，不单独计数 |
| `wb_content_bytes` | 这些消息的内容字节数：正文、思考、工具调用的输入和输出，加上子 Agent 消息的同样内容。不含原始事件（Raw）、审批、计划结构和附件。工作台没有跟踪内容大小时为空 |
| `wb_text_bytes` | 消息正文（Text），包含子 Agent，下列各项同理 |
| `wb_thinking_bytes` | 思考文本 |
| `wb_tool_input_bytes` | 工具输入 |
| `wb_tool_output_bytes` | 工具输出 |
| `wb_raw_bytes` | 消息当前保留的原始事件（Raw），可能重复包含上述内容，单独计数 |
| `wb_active_agents` | 正在运行原生会话（已连接 Agent）的会话数 |
| `wb_running_turns` | 正在回复的会话数 |

只统计内存里已有的数据：采样不会触发读取历史，也不会克隆消息。内容字节数只在采样开启时才维护：aibo 在打开工作台时根据是否启用了采样设置 `workbench.Options.TrackMemory`，之后不再改变。没有开启时，工作台不为消息记录大小，也不计算内容字节数，普通启动没有这部分开销。开启时，每个会话在消息加载、追加、流式更新时顺手维护自己的内容字节数，采样时持工作台锁的时间只与会话数成正比，不遍历消息，也不在锁内写盘。采样文件里只有这些聚合值，没有会话正文、提示词、工具输出原文或凭据。

正文、思考、工具输入和工具输出四项之和等于 `wb_content_bytes`。关闭内容跟踪时，总量和五个分项都留空。各项按当前字段字节长度统计，不累计已经被替换的增量，也不对共享底层数据去重。

`wb_content_bytes` **不是**这些消息占的堆。堆上还有字符串和结构体的头、map、原始事件、界面渲染时的副本和 Markdown 解析结果。对照存活堆观察加载的数据量与堆增长的关系。

### Agent 子进程（`agents.csv`）

Windows 上只跟踪 Agent 适配器登记的进程，以及这些进程再启动的进程：

- Agent 进程靠登记确认，不靠猜测。Claude Code、Codex 和 ACP 适配器启动 Agent 进程（包括 Claude 的探测进程）后调用 `agent.ProcessStarted`。只有开启采样时，aibo 才设置观察者（`agent.ObserveProcesses`），把这些进程登记到跟踪器。普通启动没有观察者，这一步只是一次空指针检查。
- aibo 自己启动的其他进程都不算 Agent，例如控制台宿主 `conhost.exe`、`git`、文件监视等，它们的子进程也不算。用假 Agent 跑场景时没有任何 Agent 进程，`agents.csv` 只有表头。
- `agent` 列是登记时的 Agent 类型，后代进程沿用它；`root_pid` 是登记的那个进程，也就是这个 Agent 实例；`depth` 为 1 是 Agent 本身，2 是它的子进程，依此类推。`image` 只记可执行文件名，**不记命令行和环境变量**。
- 每个进程一行，`private_bytes` 只算它自己的提交量，各进程相加不会重复计数。工作集包含共享页，相加会偏大。报告里的 `agents_private_bytes (sum)` 是各 Agent 进程私有字节的总和。
- 不按进程名匹配，所以别的应用里同名的进程（例如另一个 `claude.exe`）不会被算进来。
- 防止 PID 复用导致误归属：一个进程只有在其父进程之后创建、且父进程已退出时在父进程退出之前创建，才会被收养。跟踪期间一直持有进程句柄，系统因此不会把这个 PID 分给别的进程。进程退出后，记下最后一行（`state=exited`，带退出时间和退出码），然后关闭句柄、释放跟踪资源。
- 登记时立即打开进程。这时适配器还没有等待它退出，PID 一定还属于它。
- 缺失：两次采样之间启动又退出的后代进程看不到。登记时或列出后、打开前就已退出的进程记为 `gone`，打不开的（权限不足）记为 `denied`，每个只记一次，它们的子进程也跟踪不到。主进程的采样照常进行。

查看各进程占用：看报告里的 “Agent processes” 表，或者：

```powershell
Import-Csv agents.csv | Where-Object private_bytes | Group-Object pid, image | ForEach-Object {
  [pscustomobject]@{ process = $_.Name; peak_private = ($_.Group | ForEach-Object { [int64]$_.private_bytes } | Measure-Object -Maximum).Maximum }
}
```

## 堆快照与差异

分析构建（`go build -tags memprof ./cmd/aibo`）在设置了 `AIBO_MEMPROF_ADDR` 时，只在回环地址上提供：

- `GET /debug/pprof/heap`：与 `net/http/pprof` 兼容，`?gc=1` 表示先 GC，`?debug=1` 输出文本。`go tool pprof http://127.0.0.1:<端口>/debug/pprof/heap` 可直接使用。
- `GET /memprof/info`：运行标识、PID、进程启动时间、构建、平台。
- `POST /memprof/phase?name=…`、`POST /memprof/snapshot?name=…&gc=1`、`POST /memprof/quit`：必须带 `X-Aibo-Memprof: 1` 头。

普通构建不包含这些端点；设置了 `AIBO_MEMPROF_ADDR` 也会拒绝启动。

独立采集（不经过脚本）：

```powershell
$ep = Get-Content build\memprof\<运行>\endpoint.json | ConvertFrom-Json
go run ./cmd/aibo-memprof snapshot -addr $ep.addr -out snaps -name before-open
go run ./cmd/aibo-memprof snapshot -addr $ep.addr -out snaps -name after-open -gc
go run ./cmd/aibo-memprof diff snaps\001-before-open.pb.gz snaps\002-after-open.pb.gz
```

- 快照按编号保存（`001-名字.pb.gz`），重名也不会覆盖；旁边的 `.json` 记录时间、版本、平台、PID、进程启动时间和是否先 GC。端点不可用或返回的不是堆剖面时什么也不保存。
- `diff` 输出**后一个减前一个**：`inuse_space`（快照时仍存活的字节）和 `alloc_space`（进程启动以来累计分配的字节）各自的总量和变化最大的函数。默认按分配所在的函数（flat）统计，`-cum` 按调用栈上的每个函数统计，`-json` 输出 JSON。
- **负值**表示新快照在该函数上的字节更少，例如被释放了。参数顺序反了时，所有变化都会反号，并会提示“新快照比基准旧”。
- **采样误差**：堆剖面大约每分配 512 KiB 采一次样，再按比例放大，每个数都是估计值。单个函数上几 MiB 以内的变化可能只是噪声。
- **主动 GC**：`-gc` 会让存活字节变成当前值（不加时可能落后最多两个 GC 周期），但这次 GC 本身会释放内存并改变程序的时序，所以先 GC 和不先 GC 的快照不要混着比较。
- **跨进程**：`alloc_space` 从各自进程启动时开始累计，两个进程的差值不是两次快照之间的分配量。快照来自不同进程时 `diff` 会提示，这时只看 `inuse_space`。

## 一键运行与阶段标记（`scripts/memprof.ps1`）

脚本依次完成：

1. 建立新的运行目录。
2. 如果指定了端口，先检查是否被占用，被占用就直接失败，不去连那个端口上的实例。
3. 构建分析版 aibo 和 `aibo-memprof`，放进 `bin/`。
4. 用独立的数据目录隐藏启动 aibo：不弹出控制台窗口，输出只读进内存。
5. 读取 `endpoint.json`，确认运行标识和 PID 都是这次启动的实例（`/memprof/info` 也核对一次）。
6. 接受操作命令。
7. 让 aibo 正常退出，写 `run.json` 和 `report.html`，把结果（不含 `bin/`、`data/`、`logs/` 和任何 `.log`）压缩成 zip。

交互命令：`p <名字>` 标记阶段，`s <名字>` 采快照，`sg <名字>` 先 GC 再采快照，`q` 退出并归档。也可以用 `-Commands "phase open,snapshot a,snapshot-gc b,wait 5,quit"` 非交互运行。阶段、样本和快照共用同一个运行标识和时间轴。快照失败只给出警告，同时记成一条 `fail` 阶段，不会中断这次运行。

`run.json` 里的计数在结束时从 `phases.csv` 统计，不论是脚本的命令标记的，还是场景自己标记的：

- `phases`：`mark` 和 `start` 行数，也就是标记的时刻数加上开始的阶段数；
- `snapshots`：`snapshot` 行数；
- `snapshot_failures`：名字以 `snapshot ` 开头的 `fail` 行数；
- `requests_failed`：只由脚本统计，是被 aibo 拒绝（例如名字不合法，这种不会写进时间轴）或没有响应的快照命令数。

aibo 的标准输出和标准错误可能包含用户或 Agent 说过的内容，所以不保存标准输出。标准错误只在运行不完整时写到 `logs/aibo.stderr.log`，用来说明原因，并且永远不进归档。

主要参数：

- `-Interval`：采样间隔，默认 5s，场景运行默认 1s。
- `-Port`：诊断端口，0 表示自选。
- `-OutDir`：运行目录的父目录。
- `-Name`：加在运行目录名后面。
- `-Exe`、`-Tool`：使用已经构建好的程序，跳过构建。
- `-NoReport`：不生成报告。
- `-TimeoutSec`：场景运行的时限。

中断（Ctrl+C）或出错时，脚本先请这次启动的 aibo 正常退出，不行就结束它的进程树（只结束这一个），保留已经采到的数据，在 `run.json` 里标为 `incomplete` 并写明原因，同样归档。退出码：`complete` 为 0，其他为 1。

## 标准化场景

分析构建在设置了 `AIBO_MEMPROF_SCENARIO` 时，用 `aibo-memprof seed` 写好的固定数据和假 Agent（只有它，不检测真实 Agent，不联网）自己跑完场景后退出。依次是：

| 场景 | 做什么 | 完成的判定（可观察状态） |
|---|---|---|
| `cold-start` | 从进程启动到窗口出现 | 窗口已创建 |
| `idle` | 什么都不做 10 s | 时间到 |
| `long-session` | 打开 2000 条消息的长会话 | 工作台报告窗口正显示它，且消息已加载（`Workbench.Showing`） |
| `sequential-open` | 依次打开 8 个会话（各 200 条） | 每个都满足上述条件 |
| `switch` | 在两个会话之间来回切换 20 次 | 每次切换都满足上述条件 |
| `streaming` | 假 Agent 流式回复 400 × 512 字节 | 回合结束，最后一条回复完整且已完成 |
| `idle-reclaim` | 结束后空闲 30 s，观察运行时归还内存 | 时间到 |

每条消息 2048 字节。数据规模、操作次数、等待条件和超时（每个场景 60 s）都是固定的，记在 `scenarios.json` 的 `params` 里。场景集版本（`ScenarioSetVersion`）记在 `meta.json` 和 `scenarios.json` 里，场景或数据一变就要升版本。每个场景前后各有 `start`、`end`（失败时为 `fail`）阶段。`cold-start`、`long-session`、`switch`、`streaming` 和 `idle-reclaim` 结束时各采一次堆快照。GC 策略为 `snapshot` 时采快照前先 GC，为 `none` 时从不主动 GC。某个场景超时会标为失败并写明原因，其余场景照常运行，比较时跳过失败的场景。

单独复现某个场景（`cold-start` 总会运行）：

```powershell
powershell -File scripts/memprof.ps1 -Scenario switch -Name switch-only
powershell -File scripts/memprof.ps1 -Scenario "long-session,streaming" -Gc none
```

## 报告

```powershell
go run ./cmd/aibo-memprof report build\memprof\<运行>      # 写到 <运行>\report.html
go run ./cmd/aibo-memprof report -o r.html -max-points 300 <运行>
```

报告是一个 HTML 文件，样式和图表（SVG）都内联在里面，不需要联网、脚本或服务端，直接用浏览器打开即可。内容：

- 运行配置。
- 每个指标的首值、峰值（及时刻）、末值和净变化。字节用二进制单位，计数用整数。
- 时间曲线，带阶段竖线。
- 每个采样区间的 GC 次数。
- 缺测：长时间没有样本、丢样、某列缺值，图上的线在缺测处断开并加底色。
- 有相应数据时还会显示 Agent 进程表、场景结果，以及第一个与最后一个快照的堆差异摘要。

只有 Go 指标也能生成报告。汇总统计用全部原始数据；曲线每个时间段只保留最低点和最高点，点数有上限，峰值不会丢。

## 基线与回归比较

```powershell
go run ./cmd/aibo-memprof compare <基线运行> <候选运行>
go run ./cmd/aibo-memprof compare -thresholds t.json -metrics proc_private_bytes,go_heap_inuse_bytes -json <基线> <候选>
```

- 先核对两次运行的平台、场景集版本、数据规模和操作次数、采样间隔、GC 策略和文件格式，不一致就判为 `incomparable`，不做比较。
- 任一方某个场景失败或没跑、该场景窗口内缺样，或者运行本身不完整（丢样、写入失败、没正常结束），判为 `incomplete` 并说明原因。这两种情况都不会判为通过。
- 每个场景、每个指标给出双方的**峰值**、**结束值**和**阶段净增长**（结束值减起始值），附绝对差（候选减基线）和相对变化。基线为 0 时，相对变化记为 n/a。
- 输出开头列出两次运行的构建版本和触发警告的场景，可以不看 HTML 单独使用。

警告规则：阈值按指标设置，`abs` 是绝对增量（该指标的单位），`rel` 是相对增量（0.1 即 10%）。峰值或结束值的增量**严格大于**所有已设置的界限时发出警告，恰好等于界限不算。只设了一个界限就只看那一个。基线为 0 时相对界限无法判断，由绝对界限单独决定；如果没有设绝对界限，就不发警告，只加一条说明。阶段净增长只列出，不参与警告。默认阈值：

```json
{
  "proc_private_bytes":     {"abs": 16777216, "rel": 0.10},
  "proc_working_set_bytes": {"abs": 33554432, "rel": 0.15},
  "go_heap_inuse_bytes":    {"abs": 8388608,  "rel": 0.10},
  "go_sys_bytes":           {"abs": 16777216, "rel": 0.10}
}
```

退出码：0 通过，1 有警告，2 不可比或不完整，3 工具自身出错。

选择与更新基线：

- 在同一台机器、电源模式不变、关掉其他大型程序的情况下，对基线版本（例如上个发布的提交）连续跑两次 `-Scenario all`，用两次互相 `compare`，确认结果是 `pass`，以此估计噪声，再挑其中一次作为基线。
- 基线就是一个运行目录。把它复制到不会被清理的地方，并在名字里写上版本，例如 `build/memprof/baselines/v0.9.0-windows`。
- 以下情况要重新取基线：场景集版本或固定参数变了，换了机器或系统大版本，或者确认某次内存变化是预期的（新功能本来就需要更多内存）。在提交说明里写明原因。

## 测试

`go test ./internal/memprof/ ./cmd/aibo-memprof/` 覆盖下面这些情况：

- 默认关闭、非法间隔、连续采样、写入失败、慢盘丢样、退出时刷新。
- 进程内存（Windows 上与 `Get-Process` 交叉核对）和句柄释放。
- 用可控子进程测试 Agent 进程的并发启动、退出、异常退出码、被结束和孙进程；用模拟进程表测试 PID 复用、权限不足和进程消失。
- 诊断监听：仅限回环、Host 校验、控制头、端口冲突、快照失败。
- 快照的采集与差分方向、端点不可用、快照损坏。
- 脚本：正常、端口冲突、快照失败、中断。
- 场景：两次运行一致、超时、缺数据。
- 报告：仅 Go 数据、统计、缺测、转义、降采样保留峰值。
- 比较：无变化、改善、超阈值、恰在阈值、零基线、不兼容、失败或缺样。

工作台指标的测试在 `internal/workbench/memory_test.go`，窗口打开会话后 `Showing` 的判定在 `internal/shell/memprof_showing_test.go`。
