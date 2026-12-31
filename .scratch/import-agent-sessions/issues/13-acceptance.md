# 验证三类来源的完整导入与补导流程

Status: resolved
Blocked by: 03, 04, 05, 12

## 实施范围

用隔离工作区走通外部创建、预览导入、重启离线引用、工作台续聊、外部追加和连续两次补导。分别记录 Codex、Claude Code、OpenCode 和 Cursor 的版本与证据。

## 验收条件

- 验证原生身份、工具结果、旧引用和追加条数。覆盖跨入口去重、压缩、分支、断网及磁盘错误。区分录制、模拟与真实在线测试，跳过项不计通过。
- 常规回归可离线执行。按项目约定运行提交前检查并记录未验证范围，尤其是并发竞态、平台差异和第三方 ACP 限制。

依据[历史会话导入提案](../spec.md)。完成时在本文件记录实现、测试结果与未验证事项。

## 实现说明

新增离线与在线验收测试。在线测试还暴露了缺失时间显示为公元 1 年的问题。修复了引用标题、工具、搜索结果和概要的时间显示，并补充 internal/refs/time_test.go。

### 离线模拟（fake Agent）

`internal/workbench/import_acceptance_test.go`，随 `go test ./internal/workbench` 运行。沿用工作台现有的测试工具，并复用 11 的 `history_check_test.go` 中的 `native`、`checked`、`marked`、`held` 等函数，这些函数改名时需同步。

| 测试 | 覆盖 |
| --- | --- |
| `TestAcceptanceImportLoop` | 首页全被过滤、预览导入、重启后来源不可用仍可浏览和引用、工作台续聊、重启、外部追加两轮、补导、再次补导为零。核对原生 ID、工具结果、旧消息完全不变、引用正文逐字不变 |
| `TestAcceptanceEntrances` | 两个入口共享存储时只留一份，身份不明时须用户确认，预览后新出现的疑似会话要求重新预览 |
| `TestAcceptanceCompactionAndBranch` | 导入带压缩缺口的历史，补导越过下一次压缩，随后分支冲突、另存只读快照、重启、确认后续聊一次 |
| `TestAcceptanceSourceDisconnects` | 导入和检查时来源中途断开、未登录，恢复后重试 |
| `TestAcceptanceImportDiskErrors` | 导入涉及的六张表逐一写入失败，无残留，重启后重试只得一份 |
| `TestAcceptanceAppendDiskErrors` | 补导的四处写入逐一失败，消息和边界都不动，重启后重试成功 |
| `TestAcceptanceAppendAtOnce` | 两个窗口同时补导同一段，只追加一次 |

断网用 fake 返回 `ErrHistoryInterrupted` 模拟，磁盘错误用 SQLite 触发器模拟，都不是真实故障。

### 真实在线（可选）

`internal/contract/import_acceptance_test.go`，四个来源各一个测试，走同一条完整流程，每个来源约四轮简短对话：

```
AIBO_CONTRACT=1 go test ./internal/contract -run ContractImport -v -timeout 30m
```

- 未设置 `AIBO_CONTRACT=1`、未安装、未登录，或版本不支持读取历史（如不在 ACP 只读名单内）时跳过。跳过不计通过，原因见输出。
- “外部”指另一个 aibo 数据目录，用独立的适配器和进程创建、追加会话，被测工作台对它一无所知。
- OpenCode 使用隔离的 XDG 目录，可用 `AIBO_OPENCODE` 指定程序。Cursor 使用隔离的设置目录。Claude Code 和 Codex 使用本机登录，会在用户自己的历史里留下临时目录的会话。
- 引用正文里的来源 Agent 显示名称随适配器变化：读取时已加载适配器则用其名称（如 `Claude Code`），未加载则退回 kind（如 `claude`），Codex 同理。原测试首次离线读取、补导后在线读取，两次环境不对称，逐字比较因此失败，并非补导改动了引用。现在补导后先在线核对引用存在、已存快照和原生绑定，再以首次读取时的离线环境（只有 fake Agent）重启，核对快照并逐字比较整段正文。断言没有放宽，验证的是补导与重启不改变引用正文。修正后四个来源均通过在线复测。

## 测试结果

| 来源 | 本任务在线结果 | 版本 |
| --- | --- | --- |
| Claude Code | 通过 | 2.1.358 |
| Codex | 通过 | 0.180.0 |
| OpenCode | 通过 | 2.4.2 |
| Cursor | 通过 | 2026.11.22-e9042b2 |

spec 第二轮验证和 02 至 05 的录制样本只证明适配器协议层，不能算作本流程的在线证据。

Windows 上七个离线验收用例通过，四个在线用例同次运行全部通过（235.152 秒）。

## 没有验证

- 界面交互由 12 的模拟测试覆盖，未在真机手动操作。
- 竞态检测未运行。并发测试只覆盖同一工作台内的两次补导。
- 没有用各 Agent 自己的终端界面创建或追加会话，两种方式的记录可能不同。
- 在线流程不含真实的压缩、分支、断网和写入失败。
- 真实 Agent 之间没有已确认共享的存储，跨入口去重只有模拟证据。
- 长路径只有 04 的适配器测试，没有端到端覆盖。
- macOS 和 Linux 未运行，Cursor 在这两个平台上目前不放行读取。
- 其他 ACP 程序和版本默认禁止读取，不作兼容承诺。

## Comments

Codex 验收记录。 离线与四个在线闭环通过。外部来源通过独立数据目录和进程模拟。 常规测试与 memprof 通过，缺少 gcc，竞态检测未运行。
