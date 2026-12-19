# Windows 内存对照实验

在仓库根目录使用 PowerShell 7、Go 和可交互的 Windows 桌面。脚本会依次打开独立窗口并自动退出。保持显示器、缩放和窗口尺寸不变，不操作探针窗口。

```powershell
pwsh scripts/memprof-window.ps1
pwsh scripts/memprof-text.ps1
pwsh scripts/memprof-probe-test.ps1
go test ./internal/memprof -run 'Test(WalkRegions|QueryRegions)' -v
```

前两条默认每组运行三次，支持 `-Repeat 1` 快速验证和 `-TimeoutSec 90` 调整单进程超时（默认 60 秒）。窗口组每次就绪后等待 15 秒，一轮约两分钟。脚本只清理自己启动的进程。超时或异常时停止，保留当次目录和 failure.txt，避免把缺样当成成功。普通构建不启用这些探针。

## 一键调查及基线比较

在仓库根目录用 PowerShell 7 运行。脚本每次新建一个带随机标识的目录，依次执行 window、resize、text、stream、retention。各组复用下面的独立脚本，resize 和 retention 在同一进程内连续操作，其余每次独立启动进程。运行中保持桌面可见，不要操作测试窗口。

```powershell
# 默认每组 3 轮。先跑一轮验证环境可改用 -Repeat 1
$base = & ./scripts/memprof-investigate.ps1 -Repeat 3
# 同一台机器、相同显示条件，切换到待测版本后
pwsh scripts/memprof-investigate.ps1 -Repeat 3 -Baseline "$base"
# 只测文本和流式路径，自选结果父目录
pwsh scripts/memprof-investigate.ps1 -Scenario text,stream -OutDir build/check-memory
# 不启动窗口，按目录中 plan.json 的原始设置重建报告
pwsh scripts/memprof-investigate.ps1 -ReportDir <候选目录> -Baseline <基线目录>
```

打开结果根目录的 **report.html** 查看各组图表、每轮值、范围、中位数、相邻条件的中位数差和相对基线的绝对变化。点击进程链接查看原有时间曲线和首尾堆差异。summary.json 保留实验条件和构建信息，summary.csv 每项指标一行，内存原值以 B 计。investigation.zip 用白名单收录汇总、进程报告、采样、阶段和堆快照。解压后可以离线打开，不含 data、日志、程序和依赖副本。脚本重建报告会更新该目录的汇总文件和归档，原始采样不变。

两个目录要求实验选择、版本、轮数、平台、输入、客户区与 DPI、GC 和采样设置一致。修改输入、时序或采样语义时同步递增入口脚本的 Version。构建版本与 MyGO 版本仅展示，允许比较不同版本。窗口缩放按实际尺寸核对。表中相邻差按各组实验顺序计算，文本两条路径、两种窗口分别重新起算。

| 状态 | 解读 |
|---|---|
| complete / observed | 本次采集完整，未指定基线 |
| compared | 已对齐比较，仅对有阈值的指标报警 |
| unsampled | 至少一轮未采到对应热点，统计只用有效轮次，不进行基线判定 |
| warn | 增加量严格超过现有默认绝对和相对阈值。私有提交 16 MiB 和 10%，工作集 32 MiB 和 15%，Go Sys 16 MiB 和 10% |
| failed / incomplete | 执行失败、必要指标缺失或原始记录不完整。检查 plan.json 和进程目录，保留其他组结果 |
| incomparable | 实验条件不同，不能据此判断回归 |

PowerShell 在告警、失败或不可比时返回非零。若需区分退出码，可运行 `go run ./cmd/aibo-memprof investigation -baseline <基线目录> <候选目录>` 查看打印的状态。直接编译的工具退出码依次为 0（完整或已比较）、1（告警）、2（不完整或不可比）、3（工具错误）。累计分配和存活堆应分别解释。热点可能受采样噪声和界面合帧影响，单轮结果仅用于检查流程，正式回归建议至少三轮并复跑基线。

当 Private Bytes 明显上升而 Go 指标变化很小时，先用 VMMap 对照相同阶段的 Heap、Private Data、Image 和 Mapped File。若差异可重复且区域分类无法归因，再用 WPR 记录 VirtualAlloc 或堆分配调用栈并在 WPA 检查。当前报告不能确定原生内存持有者，也不能从 pprof 分配栈直接识别保留 Glyph 的引用链。

### 2026-12-20 完整流程复测

在同一台 Windows amd64 机器上，以 2042ad1 加本次未提交的汇总工具、MyGO 641de1523c72、96 DPI 运行全套实验两遍，每遍各一轮。首遍记录为基线，第二遍以首遍目录为 `-Baseline`。两个目录分别为 `investigation-ca666b8b0d524106a4bd274ffef0e5a3` 和 `investigation-42c2ed4a75424239970266ed115946cd`。本地产物位于 build/memprof-investigation 下，不随源码提交。

| 指标（MiB） | 基线 | 复测 |
|---|---:|---:|
| 空工作台私有提交 | 128.52 | 128.36 |
| 空工作台最大化后私有提交 | 129.89 | 129.82 |
| 200 KiB 完成态回复 Glyph | 10.94 | 10.94 |
| 400 块回复累计分配 | 2255.93 | 2340.14 |
| 400 块回复空闲 Glyph | 32.81 | 21.88 |
| 关闭独立窗口并空闲后 Glyph | 21.88 | 21.88 |

复测为 compared，335 项完成比较，21 项因缺少热点样本标记为 unsampled，没有触发已配置的阈值。每个归档均核对了 31 个进程报告链接。流式回复的空闲 Glyph 波动达到一份长文本字形数组的量级，尚不能据此推断优化收益。窗口创建的固定开销与字形数组的引用来源仍待定位。

### 2026-12-20 长回复分批排版实验

在 48b0ef4 与工作区优化版上分别运行 `-Scenario stream -Repeat 1`，使用前者为基线。仅对追加中的 Markdown 正文合并排版，8 KiB 起间隔 60 ms，32 KiB 起 120 ms。实际发生合并后停用该段流式逐字动画。修正正文、结束和中断直接交给渲染器。Updates 仍统计 View 收到的不同正文长度，不能用作 Markdown 实际重新排版次数。

| 追加次数 | 累计分配 MiB（前 → 后） | 私有提交峰值 MiB（前 → 后） |
|---:|---:|---:|
| 1 | 50.07 → 44.38 | 166.35 → 165.98 |
| 20 | 725.19 → 719.78 | 231.86 → 232.44 |
| 100 | 2309.58 → 683.40 | 288.07 → 247.87 |
| 400 | 2277.87 → 653.46 | 296.18 → 242.25 |
| 1600 | 2352.17 → 631.31 | 290.84 → 243.71 |

首版对所有长回复关闭逐字动画，在 20 块组触发峰值告警，因此缩小到实际合并的回复。上表为调整后的单轮结果，无阈值告警。使用重复字符的渲染探针，未测试真实多段 Markdown、交互手感或长时间会话。仍需多轮确认稳定性。

### 2026-12-20 MyGO 稳定版升级与 Shell 队列

在 aibo `fefba01` 上仅更换 MyGO，固定 `x/sys v0.49.0`。Windows stream 探针发送 200 KiB 重复文本，400 次分块，约 4 秒。每组独立运行三次，表中为中位数。

| MyGO | 到 final 累计分配增量 MiB | start 到 final 私有内存峰值 MiB | idle 存活堆 MiB | LayoutMS |
| --- | ---: | ---: | ---: | ---: |
| 641de1523c72 | 660.58 | 246.86 | 41.45 | 4056 |
| v0.11.1 | 651.91 | 216.13 | 41.33 | 4057 |

私有内存峰值范围从 242.62–252.19 降到 215.25–218.11 MiB。其余指标变化落在采样波动内。LayoutMS 包含发送时间。此探针绕过 Workbench 订阅，不能衡量下述队列优化。

在 v0.11.1 上运行 `go test ./internal/shell -run '^$' -bench PendingReplies -count 3`。每批连续入队同一回复的 16 个预生成快照，模拟 UI 尚未取走更新。合并相邻快照后，每批 Wake 请求从 16 降到 1，队列分配从 744 B 降到 24 B，耗时中位数从 343.9 ns 降到 177.4 ns。该基准使用计数回调，未计入消息创建、窗口实际唤醒或渲染成本。

## 读取结果

每次新建 `build/memprof-investigation/<类型>-<GUID>/`。mygo.txt 记录依赖版本，runs.csv 逐次列出结果，summary.csv 按组列中位数，字节列均以 B 为单位。各进程有自己的 data、[采样记录和堆快照](memory-profiling.md)、probe.json 与 regions-before/after.json。窗口以第二次进入 View 确认首轮布局已执行，记录客户区物理尺寸和 DPI。尺寸不一致时不给出汇总。

- before 是主动 GC 前的标记，after 是强制 GC 并写完 pprof 后的标记。写快照也会产生短期分配。看常态用 before，看存活对象用 inuse_space。
- 对每个标记按 PID 调用 VirtualQueryEx，按 SampleSeq 对齐 samples.csv。扫描紧随样本，非原子操作。Bytes.Committed 等于 Private、Mapped、Image 三种已提交地址区域之和。Reserved 和 Free 分开列出。MEM_PRIVATE 与进程 Private Bytes 口径不同，映像和映射区也可能有私有写时复制页面。不要用这些区域总量推算实际驻留量。扫描失败时 Bytes 为 null，Error 记录原因。
- 文本组 layout.txt 保存 pprof 源码归因。Live 是采样估计的存活堆。ParagraphFlat 是段落函数直接分配，ParagraphCum 包含下游调用，Glyph 是函数中分配字形切片的采样值，三者有包含关系。未采到或分配点无法唯一识别时留空，Samples 列给出有效次数。LiveDeltaPerByte 为同路径相对空输入的存活堆中位数增量除以输入字节数。小样本误差可能大于增量，负值也保留。

## 窗口缩放与流式实验

```powershell
pwsh scripts/memprof-window.ps1 -Scenario resize
pwsh scripts/memprof-stream.ps1
go test -tags memprof ./cmd/aibo -run TestProbe
```

缩放组分别启动一个 MyGO 空窗口和一个使用假 Agent 的空工作台，每个进程连续跑三轮，以便观察是否逐轮增长。每轮依次请求 800×600、1280×720、1920×1080、最大化、恢复启动尺寸、最小化、还原。每 200 ms 检查一次，状态和尺寸稳定至少 15 秒才采集。每个窗口另有启动基线，默认总计约 12 分钟。`-Repeat` 在这里指定每个窗口内的轮数，`-TimeoutSec` 是每个进程的超时。

resize.csv 记录实际客户区，Limited 表示与请求的尺寸不符。最小化的尺寸和面积留空。before / after 分别对应写 GC 快照前后，private 是进程私有提交，heap 是 HeapAlloc，regions 是 MEM_PRIVATE 提交量，delta 是与本进程启动基线同口径的私有提交差。比较每轮 original 和 restore 两行，检查恢复到相同尺寸后是否仍在增长。

流式组每次新开一个进程，假 Agent 将固定 200 KiB 的 x 一次性发出，或在 4 秒内按绝对时间均匀发出 20、100、400、1600 块。用独立的字符串缓冲区将事件交给 Shell.reply，流式期间走 markdown.Stream，完成后走 markdown.View。沿用 720 逻辑像素栏宽。只测这条渲染路径，不包含完整工作台的事件入库、历史列表和滚动。Chunks 是收到的追加次数，Updates 是 View 看到不同文本长度的次数，不等于显示器呈现帧数。EmitMS 计到回合结束，LayoutMS 计到第二次完成态 View 返回主循环。

每次取 start、final 和 idle 三个强制 GC 快照，分别在回复前、完成布局后、再空闲 30 秒后采集。runs.csv 中 allocated_since_start 为相对 start 的累计分配增量，包含采样开销，live 和 glyph 为各时点的存活估计。peak_private 统计上一标记至当前标记间的采样峰值，100 ms 间隔可能漏掉短峰。summary.csv 列出各组中位数。可用 `pwsh scripts/memprof-stream.ps1 -ReportDir <目录> -Repeat <轮数>` 从已有快照重建汇总，会更新该目录中的报告。

## 2026-12-19 缩放实验

MyGO 641de1523c72，96 DPI，42 个阶段均成功。下表为各轮稳定 15 秒后主动 GC 前的私有提交量，单位 MiB。恢复为最小化后还原到 1164×771。

| 窗口 | 800×600 | 最大化 2560×1392 | 恢复 |
|---|---|---|---|
| MyGO | 125.21 / 125.43 / 126.01 | 125.36 / 125.51 / 125.92 | 125.37 / 125.91 / 126.03 |
| aibo | 130.18 / 131.02 / 131.02 | 130.77 / 131.09 / 131.08 | 131.03 / 131.08 / 131.40 |

面积增至 7.42 倍，两组同轮的私有提交变化均小于 0.6 MiB，HeapAlloc 变化小于 0.22 MiB。最后一轮恢复值比第一轮分别高 0.66 和 0.37 MiB。未观察到稳定占用随面积成比例变化。实验不覆盖瞬时分配、独立显存和窗口创建前的原生分配栈。

## 切换和关闭会话视图

```powershell
pwsh scripts/memprof-retention.ps1
pwsh scripts/memprof-retention.ps1 -SkipLargeLayouts
pwsh scripts/memprof-retention.ps1 -SkipLargeLayouts -SkipHeldText
go test -tags memprof ./cmd/aibo -run TestRetentionFixture
```

同一进程默认连续三轮（可用 `-Repeat` 指定），每轮依次在主窗口显示一条已完成的 200 KiB 回复、切到空会话、用独立窗口显示长会话、关闭独立窗口、空闲 30 秒、回主窗口重开。主窗口没有关闭旧标签页的操作，关闭指销毁独立窗口，主窗口仍显示空会话。下一轮 open 是在上轮 reopen 基础上再次选中长会话。实验使用隔离的 SQLite 数据目录，不删除会话。

每次操作检查工作台的可见会话和独立窗口登记，等待目标窗口再完成两帧。空闲期不主动刷新。显示长会话时校验正文摘要和消息状态。每步强制 GC 取快照。runs.csv 中 Delta 为相邻阶段差，RoundDelta 为上轮同阶段到本轮的差，单位 B。未采到的分配点留空。可用 `-ReportDir <实验目录>` 按原轮数重建报告。

两种可选开关只影响当前实验目录下复制的 MyGO 和独立 modfile，保留编译条件以供复核。SkipLargeLayouts 在 internal/text/layout.go 的 LayoutFrom 中只允许估算大小不超过 8 MiB 的布局进入文本系统缓存。SkipHeldText 在 ui/layoutcache.go 中跳过将至少 204800 字节的文本布局写入节点的两个复用槽。这些开关不保证所有引用立即消失，跳过复用也可能增加重新排版的成本。

### 2026-12-19 视图保留结果

三组各一个进程，每组 18 张有效快照。每张都记录到两个已加载会话、一条消息和 204800 B 内容。默认组 Glyph 估计值如下，单位 MiB。

| 轮次 | 打开 | 切到空会话 | 独立窗口 | 关闭 | 空闲 | 重开 |
|---|---:|---:|---:|---:|---:|---:|
| 1 | 10.94 | 10.94 | 21.88 | 21.88 | 21.88 | 32.81 |
| 2 | 32.81 | 21.88 | 21.88 | 21.88 | 21.88 | 32.81 |
| 3 | 32.81 | 21.88 | 21.88 | 21.88 | 21.88 | 32.81 |

只跳过大型布局缓存时，各阶段 Glyph 与默认组相同。同时跳过长文本节点复用时，三轮空闲均为 22.38 MiB，重开均为 33.32 MiB。0.50 MiB 差异接近采样粒度。没有观察到两个开关降低空闲保留量，也没有逐轮无界增长的证据。关闭独立窗口没有卸载工作台数据。分配点汇总包含其他界面文字，不能说明具体哪几个对象仍引用这些数组。首次打开使用已完成消息，与流式实验分开解读。

## 2026-12-19 流式实验

每组 3 次，物理客户区 1164×771、96 DPI、字号 14，输入摘要一致。表内为中位数，内存单位 MiB。峰值为从开始到完成布局的采样峰值。累计分配为此阶段 alloc_space 的增量，包含后来被回收的对象。空闲列为 30 秒后强制 GC 的快照。

| 追加次数 | 文本更新次数 | 私有提交峰值 | 累计分配 | 空闲存活堆 | 空闲 Glyph |
|---:|---:|---:|---:|---:|---:|
| 1 | 1 | 162.74 | 43.06 | 28.87 | 10.94 |
| 20 | 20 | 237.11 | 722.25 | 43.67 | 21.88 |
| 100 | 100 | 284.07 | 2194.81 | 67.58 | 43.75 |
| 400 | 156 | 284.12 | 2297.84 | 64.51 | 43.75 |
| 1600 | 165 | 284.49 | 2327.20 | 44.05 | 21.88 |

400 块组空闲 Glyph 分别为 32.81、43.75、43.75 MiB。无需加载其他会话即可达到接近旧场景的量级。1600 组更新次数与 400 组接近，空闲占用反而更低。结果支持调查流式布局的重复分配和完成后仍保留的排版结果，不能据此判定引用持有者或泄漏。两套探针同时在桌面运行，帧合并与调度有关，跨版本比较宜单独复跑。

## 2026-12-15 本机记录

Windows amd64，MyGO 641de1523c72，客户区 1164 × 771，96 DPI。以下取三次中位数，单位 MiB。独立 Go 组单独补测，其余窗口组共用同一份分析构建。

| 窗口组 | 启用组件 | GC 前 Private Bytes | GC 前 MEM_PRIVATE |
|---|---|---:|---:|
| go-only | Go 与采样器，无 MyGO、SQLite | 47.46 | 14.01 |
| go-idle | aibo 链接和包初始化，无窗口 | 53.70 | 19.27 |
| mygo-window | 新建透明 Mica 空窗口 | 117.29 | 78.37 |
| mygo-text | 加入短文本 | 115.23 | 76.29 |
| mygo-widgets | 再加入两个按钮 | 116.14 | 77.28 |
| aibo-shell | 空库、最小工作台和真实 Shell | 120.06 | 81.14 |
| aibo-empty | 完整启动流程，空库、假 Agent、禁用真实探测 | 120.95 | 81.99 |

最大一步是创建 MyGO 窗口，Private Bytes 增约 63.6 MiB。空白窗口三次约 115.4–134.3 MiB，不能据相邻小差值认定控件节省内存。空界面仍需真实工作台读取偏好，因此 shell 组已包含空 SQLite 库。区域分类不能证明具体由驱动、框架或其他模块持有。受控 VirtualAlloc 提交 128 MiB 时，扫描的私有提交从 13,553,664 B 增至 147,787,776 B。

文本组固定 720 逻辑像素栏宽、默认字体、字号 14、默认换行。使用连续 ASCII x，与标准流式场景的字符相同。plain 调用 ui.Text，reply 调用 Shell.reply 的完成态 Markdown 路径，两者均一次性传入整段，不加载历史或连接真实 Agent。每次记录输入 SHA-256。

| 输入 | plain 存活堆 | reply 存活堆 | 两组各自 Glyph |
|---|---:|---:|---:|
| 空 | 3.51 | 4.55 | 未采到 |
| 64 KiB | 20.74 | 14.74 | 3.50 |
| 128 KiB | 33.16 | 22.34 | 7.00 |
| 200 KiB | 44.83 | 31.69 | 10.94 |
| 256 KiB | 62.05 | 43.86 | 14.00 |

200 KiB 时两条路径均采到 11,468,800 B 的字形数组，约每输入字节 56 B。仅对这组重复字符成立。旧 accept2 场景包含多会话、切换和流式回复，回收后该分配点约 46.53 MiB。一次性加载未复现这一规模。下一步分别控制追加频率、可见性和会话生命周期，不能从分配栈直接推断谁保留了对象。
