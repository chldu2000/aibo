# 筛选候选会话并提供只读预览

Status: resolved
Blocked by: 01, 07

## 实施范围

在 internal/workbench 统一列表与手填 ID 的来源校验。筛除已管理项，处理确认同源和疑似重复两种情况。按活跃时间展示，预览首尾、缺口、能力和版本。

## 验收条件

- 首屏全被过滤时继续翻页。拒绝目录不明、子目录、其他 worktree、路径形式的 ID 及空正文。疑似重复可查看已有记录或确认继续。
- 仅在用户发起时查询。锁外执行外部调用，切换来源或取消不会显示旧结果。运行中可以预览，取消不写库。

依据[历史会话导入提案](../spec.md)。完成时在本文件记录实现、测试结果与未验证事项。

## 实现说明

代码在 `internal/workbench/history_discovery.go`（来源与列表）和 `history_discovery_preview.go`（预览与确认），测试在 `history_discovery_test.go`。

给后续任务的接口：

- `Workbench.DiscoverHistory(changed)` 返回一个窗口专用的 `HistoryDiscovery`。`Select`、`More`、`Preview` 立即返回，在后台查询，状态变化后调用 `changed`（任意 goroutine，不得阻塞）。界面只按 `State()` 显示。切换来源、`ClosePreview`、`Cancel`、`Close` 会取消查询，来源不理会取消时，晚到的结果也不进入状态。
- 列表每次至少取到一条新候选或读到末尾，中断后保留已有候选，`More` 从断点重试。累计候选按活跃时间倒序，时间不明的排在最后。只能列举、不能读取的来源返回 `agent.ErrHistoryUnsupported`，能力仍在 `State().Support` 中。
- 手填 ID 与候选共用 `Preview`。结果含首尾各 5 条、总数、缺口、压缩、能力、版本和边界，不保留整段历史。已管理时返回 `*HistoryManagedError`（07 的 `store.ManagedError` 的别名），带已有会话 ID。
- `HistoryPreview.Confirm(distinct)` 得到交给 09 的 `HistoryPick`。运行中返回 `ErrHistoryRunning`，疑似重复且用户未确认时返回 `ErrHistorySuspected`。它不写库，09 仍须重验，并检查疑似项是否多于 `HistoryPick.Suspected`。

规则与取舍：

- 目录只与工作区路径及其符号链接解析结果逐字比较，Windows 忽略大小写和 `\\?\` 前缀。记录里的路径不解析、不访问，以免触发网络共享访问。因此经另一条符号链接记录的同一目录会被跳过。
- ID 含路径分隔符、控制字符、盘符或以 `~` 开头，以及为 `.`、`..` 或超过 512 字节时拒绝，不交给适配器。读取后再核对返回的 ID、来源、目录和版本，并按来源给出的 ID 写法再次查重。
- 日志只记数量和 Agent，不记标题、ID、目录和正文。
- 与 07 的接口已核对：查重用 `FindNative`。目前没有适配器填写 `Store`，所以不传 `SameStore`，跨入口的相同 ID 一律算疑似。
- 临时旁问会话占用的原生会话同样视为已管理或疑似。10 打开已有会话前应检查 `Session.Temporary`。

## 测试结果

验收命令为  `go test ./internal/workbench` 和 `scripts/check.sh`。

## 没有验证

- 只用假 Agent 编写了测试，没有连接真实的 Claude、Codex 或 ACP 来源。
- 路径的 Windows 写法只在 Windows 上测试，符号链接工作区没有测试。
- aibo 自己的原生会话在 ID 落库之前可能短暂出现在候选中，由 09 写入时复查。

## Comments

Codex 验收记录。工作台发现与预览测试通过。 合并快照常规测试和 memprof 通过，缺少 gcc，未运行竞态检测。
