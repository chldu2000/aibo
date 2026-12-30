# 05: 旁问、跨 Agent 旁问、分叉与编辑重发

Status: ready-for-human

**What to build:** [规格](../spec.md)的 P1「旁问与分叉」。

- [x] 旁问：用会话引用快照开一个临时的只读会话，可连续追问，可跨 Agent
- [x] 只有适配器能强制只读的 Agent 才能选；不能选时说明原因
- [x] 发送前显示接收方、快照范围和截止点
- [x] 详情面板的「旁问」页；引用回主会话、保存为会话、丢弃
- [x] 从已完成轮次分叉，编辑后重发（原提示放回输入框），首轮从空上下文开始
- [x] 分叉保留已收到的引用，界面写明来源和共用工作区
- [x] 中英文文案
- [x] 用真实 Claude Code 和 Codex 跑契约测试
- [x] 抓取脱敏的真实协议样本，检查后放进 `testdata`

## 实现说明

- `internal/agent/fork.go`：两项可选能力。`Forker` 表示能在轮次边界分叉，`ReadOnlyEnforcer` 表示能强制只读。没有实现就不开放，ACP 目前两项都没有。
- 轮次边界只取 Agent 自己说的：`TurnEnded.Boundary`，Codex 是轮次 ID，Claude Code 是该轮最后一条 assistant 消息的 uuid。没有边界、没有正常完成或之后压缩过的轮次不能分叉，界面写明原因，不退而求其次。
- `internal/agent/codex/start.go`：`thread/fork` 带 `lastTurnId`，再核对新线程的最后一轮就是目标轮，否则报错。只读用 `read-only` 沙箱加 `never`，关掉用户配置的 MCP 服务器、apps、plugins 和 hooks，并核对 Codex 回报的沙箱。
- `internal/agent/claude/fork.go`：`--resume … --resume-session-at … --fork-session`。只读时内置工具只留 Read、Grep、Glob，不加载其他 MCP 服务器、技能和 hooks，其余请求一律拒绝。
- `internal/workbench/side.go`：旁问是带 `Temporary`、`ReadOnly` 的会话，不进会话列表、搜索和主会话记录。万一还有审批请求，自动拒绝。退出 aibo 后临时旁问会清理；已被引用的改为归档，引用仍可读。保存后恢复为该 Agent 的默认模式，不再只读。
- `internal/workbench/fork.go`：历史立即复制，原生会话在新会话第一次发送时才分叉。队列、规则、输入框草稿不复制；引用复制一份，仍按原来的编号读取；附件另存一份。aibo 不创建 Git worktree。
- 第 20 个迁移：会话的来源、临时和只读标记，轮次的原生会话和边界，引用的原编号。

## 契约测试

会使用已登录的账号，两个 Agent 合计约 34 个很短的轮次。只用临时目录，Agent 要求的操作一律拒绝。

```powershell
$env:AIBO_CONTRACT = "1"
$env:AIBO_CONTRACT_CAPTURE = "$PWD\build\branch"   # 可选，必须是绝对路径
go test ./internal/contract -run 'ContractSide|ContractFork' -v -timeout 30m
```

设了 `AIBO_CONTRACT_CAPTURE` 时，两个 Agent 都会抓取：

- 每次启动进程（包括恢复和分叉）单独一个文件，如 `TestContractForkAtATurn-claude-01.jsonl`，编号是启动顺序。`-claude` 是主会话的 Agent，文件首行的 `launch.agent` 才是这个进程的 Agent。重跑同一个测试会先删掉它上次的文件。
- 首行是脱敏的启动参数：只留已知的参数名，值一律写成 `<arg>`，`--resume` 和 `--resume-session-at` 的值换成匿名编号。
- 同一次运行里，同一个 ID 在所有文件里的匿名编号相同，所以能核对 `thread/fork` 的 `lastTurnId`、Claude Code 的 `--resume-session-at` 与原会话的轮次边界。编号由只在这次运行中有效的随机密钥算出，密钥不写入文件，不同运行的编号对不上。
- 其余内容只留白名单字段。路径、配置、令牌、账号、工具参数都不保留，正文只留测试用词。放进 `testdata` 前仍要看一遍。

只跑一个 Agent：`-run 'Contract(Side|Fork).*/^claude$'` 或 `/^codex$`。旁问测试会同时用到装好的另一个 Agent。

| 测试 | 要证明的事 |
| --- | --- |
| `TestContractSide` | 能读快照；被要求写文件时写不出来；能追问；主会话不知道旁问的内容 |
| `TestContractForkAtATurn` | 在第一轮后分叉和重发第二轮，都不知道第二轮的暗号；三个会话之后互不影响 |
| `TestContractForkEdges` | 重发首条消息时上下文为空；分叉后仍能读取继承的引用 |

## 真实协议验收

2026-12-31，上表的测试在 Claude Code 2.1.358 与 Codex CLI 0.180.0 上均通过。复测保存了 13 份脱敏样本，见 internal/contract/testdata/branch。验收结果如下：

- 旁问：同 Agent 和跨 Agent 都能读快照、能追问，被要求写文件时工作区没有出现文件，主会话不知道旁问的内容。
- Claude Code 的 `--resume-session-at` 加 `--fork-session` 在指定轮次截断上下文，原会话不变。
- Codex 的 `thread/fork` 按 `lastTurnId` 截断，新线程的最后一轮就是目标轮；只读旁问启动时回报的沙箱是只读。
- 重发首条消息时上下文为空，分叉后仍能读取继承的引用。

## 未验证


- `--resume-session-at` 不在 Claude Code 的帮助里，升级后要重跑契约测试。
- 契约测试没有专门触发进程退出后的恢复，也没有检查用户自己的 MCP 服务器、插件和 hooks 在只读旁问里确实关闭。
- 界面经过自动测试，未人工目测。

## 已知限制

- ACP Agent 不能旁问或分叉，只能从空上下文重发首条消息。
- 升级前的轮次没有记录边界，不能分叉。
- 旁问没有待发队列、插话、附件和命令；回复期间不能发送下一条。
- 会话的独立窗口里可以分叉（在主窗口打开），没有「编辑后重发」。
- 丢弃旁问只删除 aibo 的记录，CLI 自己保存的原生会话仍在磁盘上。
- 只读限制的是修改，不限制 Agent 读取工作区以外的文件。
