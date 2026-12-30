# 在 aibo 中使用 OpenCode、Cursor CLI 和其他本机 ACP Agent

## 使用 OpenCode

安装 OpenCode，并在它自己的终端里确认模型可用。打开 aibo 的 Agent 设置页，检查 OpenCode 的路径和版本。Windows 默认会查找 `%USERPROFILE%\.opencode\bin\opencode.exe` 和 PATH，macOS 也会查找 `~/.opencode/bin`。如果装在别处，点击 OpenCode 卡片上的 **编辑…** 选择可执行文件。新建会话时选择 **OpenCode** 即可。默认启动命令为 `opencode acp`。

要把已有对话交给 OpenCode，从源会话创建会话引用并发送到 OpenCode 会话。aibo 随消息发送摘要，OpenCode 可以通过 MCP 工具读取该引用确定的消息范围。接收方只获得快照的访问权，源工作区目录不会加入它的可读目录列表。

## 使用 Cursor CLI

按 [Cursor 的说明](https://cursor.com/docs/cli/installation) 安装 Cursor CLI，在终端里运行 `cursor-agent login` 登录。Agent 设置页用 `cursor-agent status --format json` 检查是否已登录（不显示账号），未登录时给出在终端里登录的按钮；登录后点 **重新检测**。会话启动时 Cursor 报告未登录（ACP 的 `-32000`）时，消息不会发出，留在输入框里，设置页随之显示未登录。aibo 预置了 **Cursor**，启动命令为 `cursor-agent acp`（安装脚本同时装了 `agent`，aibo 不找这个太常见的名字）。要求 2026.11.22 或更新的版本。

- **Windows**：安装脚本只装启动脚本（`%LOCALAPPDATA%\cursor-agent\cursor-agent.cmd` 和 `.ps1`），由它经 PowerShell 运行 `versions\<最新版本>\node.exe index.js`。aibo 在 `%LOCALAPPDATA%\cursor-agent` 和 PATH 里找到这个安装后，直接运行最新版本目录里的 `node.exe` 和 `index.js`，这样结束会话时 Cursor 的进程也会结束。在 **编辑…** 里把命令改成别处的 `cursor-agent.cmd` 或某个版本目录里的 `node.exe` 也可以。启动脚本会先把下载好的更新换上来，aibo 不做这一步：更新在下次从终端运行 Cursor 时生效。
- **macOS / Linux**：安装脚本放的是 `~/.local/bin/cursor-agent`，按普通可执行文件查找。尚未实测。

模型、推理强度和模式：

- aibo 握手时请求 Cursor 的参数化模型列表（`clientCapabilities._meta.parameterizedModelPicker`），模型菜单是 Cursor 的模型 ID 和名称。**Auto** 的 ID 是 `default` 或 `auto-smart`（随账号而变）。推理强度是当前模型的一项，名称和取值随模型变（`effort`、`reasoning_effort` 或 `reasoning`）。有的模型把思考开关（`thinking`，取值 `true` / `false`）也标成同一类并且排在前面，aibo 用取值不是 `true` / `false` 的那一项。`auto-smart` 没有推理强度，它的 **Optimize For**（`intelligence` / `balanced` / `cost`）显示在推理强度菜单里。没有这些项的模型（包括 ID 为 `default` 的 Auto）菜单里没有推理强度。Cursor 的推理强度没有“默认”一档；每个模型记着自己上次用的推理强度，换模型不重置。
- **在 aibo 里换模型会改 Cursor 自己的设置。** Cursor 把通过 ACP 选的模型和各模型的参数写进 `~/.cursor/cli-config.json`，终端里的 Cursor 下次启动就用这个模型，反过来也一样。aibo 只在选择和当前不同时才切换。新会话没有指定模型时，用的是 Cursor 上一次的选择。
- Cursor 的 **Context**、**Fast** 选项不在 aibo 里显示，用 Cursor 记住的值。
- 模式是 `agent`、`plan`、`ask`。没有在 `agents.json` 里标注时，`agent` 按“注意”显示并作为默认，`plan`、`ask` 按安全、只读显示。工具审批由 Cursor 自己的配置决定；aibo 不加 `--force`、`--auto-review`、`--sandbox` 这些启动参数。
- 审批：Cursor 对不在它允许列表里的 shell 命令询问，aibo 显示 Cursor 给的“仅此一次”“始终允许”“拒绝”。读文件、搜索和 aibo 的 MCP 工具（引用）不询问。MCP 工具前缀用默认的 `aibo_`。
- 网络不稳时，Cursor 有时把错误（`Error: RetriableError: …`）当作回复文字发出，aibo 照原样显示；新建会话也可能要几十秒。aibo 为 Cursor 等 90 秒（其他 Agent 45 秒），超过时报告 Agent 没能启动，稍后重试即可。
- Cursor 不能删除会话，但没发过消息的会话在进程结束后就不在它的会话列表里了。aibo 第一次需要列表时，在空的临时目录里用 Cursor 建一个探测会话，只读出模型和模式，不切换模型（每次切换都会写进 Cursor 的设置），也不发消息。各模型的推理强度来自 `cursor/list_available_models`，这一次调用不改当前模型。探测要 10–30 秒。

## 登记另一个 ACP 实例

打开 **设置 → Agent → 添加 Agent…**，填写显示名称、稳定的 Agent ID 和可执行文件。启动参数每行填写一个，路径中的空格会保留。若该 Agent 使用自己的 MCP 工具命名方式，可修改工具前缀。保存后 aibo 会检测可执行文件，并将新 Agent 加入新建会话菜单。配置会保存在当前数据目录的 `agents.json` 中，下次启动仍然有效。

### 修改和移除

在 **设置 → Agent** 中，点击 OpenCode 或自定义 Agent 卡片上的 **编辑…**，即可修改显示名称、可执行文件、启动参数、MCP 工具前缀和协议版本。参数每行一个，例如 `--config` 与含空格的配置路径应分别占一行，路径无需加引号。Agent ID 固定，旧会话仍指向同一实例。保存后，新会话和已有会话的下一轮使用新配置，正在进行的轮次可以完成。

点击卡片上的 **移除…** 并确认后，该 Agent 会从新建会话菜单移除。历史消息仍可查看。要继续使用原会话，可用相同 ID 重新添加 Agent，或点击 **恢复默认 OpenCode**（**恢复默认 Cursor**）。恢复后的 OpenCode 使用默认命令 `opencode` 和启动参数 `acp`，Cursor 使用 `cursor-agent` 和 `acp`。续聊还需要 Agent 保有对应的原生会话数据。

### 手动编辑配置文件

在 **aibo 当前数据目录** 中创建 UTF-8 编码的 `agents.json`，然后重启 aibo。默认目录在 Windows 上是 `%LOCALAPPDATA%\aibo`，在 macOS 上是 `~/Library/Application Support/aibo`。如果更改过数据目录或设置了 `AIBO_DATA_DIR`，使用更改后的目录。

下面的配置用已安装的 OpenCode 增加一个名为 **OpenCode Lab** 的实例。也可以换成其他本机 ACP 程序的命令和参数。

```json
[
  {
    "id": "opencode-lab",
    "name": "OpenCode Lab",
    "command": "opencode",
    "args": ["acp"],
    "toolPrefix": "aibo."
  }
]
```

| 字段 | 含义 |
| --- | --- |
| `id` | 会话持久化的身份。以小写英文字母开头，后续可用小写字母、数字、下划线和连字符。每套配置需要自己的 ID。`claude`、`codex`、`fake` 已保留，`opencode`、`cursor` 专用于修改预置的 OpenCode 和 Cursor 实例。 |
| `name` | 工作台显示名，可以改名。 |
| `command` | 可执行文件的名称或绝对路径。Windows 选择 `.exe`。对于脚本型 Agent，可填写本机运行时的可执行文件，将脚本绝对路径放在 `args` 中。 |
| `args` | 启动参数数组，默认空数组。每项作为一个参数直接传入，其中的空格无需再加引号。 |
| `toolPrefix` | 引用摘要中，Agent 在 MCP 工具名前看到的前缀。默认 `aibo_`。OpenCode 1.19.6 使用 `aibo_read_reference`，2.4.2 的 Code Mode 使用 `aibo.read_reference`。内置 OpenCode 会根据检测到的版本选择。 |
| `modes` | 可选。按模式 ID 标注 ACP 不报告的信息：`risk` 为 `safe`、`caution` 或 `danger`（省略即 `caution`，对应界面上的安全、注意、危险），`readOnly` 表示该模式不改文件，`default` 表示新会话的默认模式（最多一个）。没有标注的模式按“注意”、非只读显示，切换前不会再确认，所以 Agent 有不经询问就执行操作的模式时，请标为 `danger`。例如 `"modes": {"bypassPermissions": {"risk": "danger"}}`。设置页编辑 Agent 时保留这一项，但不提供编辑界面。 |
| `protocol` | 可选。`v1` 只用 ACP v1，`v2` 只用 ACP v2（预览），`auto` 先请求 v2，Agent 只支持 v1 时改用 v1 重新连接。省略即 `v1`。更改在下次连接时生效。 |

文件中没有 `opencode`（`cursor`）条目时，aibo 加载预置的 OpenCode（Cursor）。在设置页移除它会保存 `{"id":"opencode","removed":true}`（`cursor` 同理），重启后仍然生效。移除自定义 Agent 则直接删去对应条目。请为不同的 Agent 分配不同的 `id`。

## 兼容范围

| 操作 | 当前行为 |
| --- | --- |
| 新建与对话 | 每个工作台会话独占一个 stdio 进程，按 `protocol` 设置协商版本，默认 ACP v1。用户登记的可执行文件在启动会话和读取模型、模式列表（见下）时进行协议握手。回复、思考、计划和工具结果进入工作台时间线。回复按 Agent 给的 `messageId` 分条；没有 `messageId` 时（ACP v1 里它是可选的，Cursor CLI 就不给），工具调用和计划更新之前的文字是一条，之后的是另一条，按发生的顺序显示。 |
| 协议版本 | `auto` 最多回退一次，而且只在 Agent 明确表示不支持 v2 时回退。登录失败、超时和进程退出按原样报告，不降级。双方没有共同版本时，错误会列出请求的版本、Agent 支持的版本和可用的设置。Agent 卡片显示上次协商到的版本。v2 仍是预览功能，aibo 的实现只用模拟 Agent 验证过。 |
| 追加消息 | 以 v2 连接时，可以在 Agent 工作中追加文字消息，由 Agent 决定处理时机。Agent 没有说明归属时，消息只标为“追加消息”。等待审批或回答时只能排队。v1 连接只提供排队。 |
| 引用 | 工作台会话要求 Agent 声明支持 HTTP MCP。新建和续接都会传入当前工作区和该会话的 MCP 地址、Bearer 令牌。缺少 HTTP 支持时，启动会报告原因。 |
| 审批与停止 | 显示 Agent 给出的选项，用原选项 ID 答复。等待审批时停止，会同时通知 Agent 取消轮次并取消挂起的审批。Agent 提前退出时，工作台结束该轮并保留已收到的内容。 |
| 表单提问 | aibo 在握手时声明 `clientCapabilities.elicitation.form`。在回合中的会话作用域内，`elicitation/create` 以问题卡显示单选、多选、文本、数字和开关。提交时回 `accept` 和类型化的 `content`，拒绝时回 `decline`，停止回合或关闭会话时回 `cancel`。会话外的表单回 `decline`，未声明的模式回 `-32602`。 |
| 重启续聊 | 优先使用 `session/resume`。只支持 `session/load` 时，在其响应前跳过历史回放，已有时间线由 aibo 保管。如果 Agent 无法恢复原生会话，工作台进入已有的恢复流程。 |
| 模型、推理强度与模式 | 按 ACP 的 `configOptions` 读取和切换：category 为 `model`、`thought_level`、`mode` 的配置项分别对应输入框底部的模型、推理强度和模式菜单，名称和取值沿用 Agent 的原文（例如 OpenCode 的 `default`）。只提供旧接口 `modes` 的 Agent 用 `session/set_mode` 切换模式。列表要在会话里才能拿到：Agent 声明支持 `session/delete` 时，aibo 第一次需要列表时在空的临时目录里建一个探测会话，逐个模型读出推理强度，然后删除它；不支持删除的 Agent 不探测，先用它新建一个会话后菜单才有内容（预置 Cursor 例外，见上）。之后每个会话看到的列表也会更新菜单。模式的风险等级来自 `modes` 字段（见上），没有标注的按“注意”显示。OpenCode 的 `build`、`plan` 是 Agent 角色，实际权限由 `opencode.json` 决定；预置 OpenCode 在自己的配置没有 `modes` 时，把 `plan` 标为安全、只读，`build` 标为注意、默认。写了 `modes` 就只用写出的标注。预置 Cursor 同样有内置标注，并请求参数化的模型列表（见“使用 Cursor CLI”）。 |
| 改文件的调用 | 工具结果里 `type: "diff"` 的内容按文件交给工作台，会话里显示为“文件名 +N −M”，展开是差异。ACP 只给改前改后的全文（`oldText`、`newText`），差异由 aibo 逐行算出，带 3 行上下文；没有 `oldText` 的按新建文件处理。OpenCode 2.4.2 新建文件时不给 `diff`，这类调用照旧显示结果文字。Cursor CLI 2026.11.22 新建文件时 `oldText` 是 `"-- /dev/null"`、`newText` 以 `"++ b/路径"` 一行开头，aibo 去掉这一行后按新建处理。抓取数据见 `internal/agent/acp/testdata/*-edit.jsonl`。 |
| 附件 | 文件以路径发送，图片仅在对端声明支持时发送。 |
| Agent 命令 | 在输入框开头打出 `/` 时，列出 Agent 用 `available_commands_update` 报告的命令（[ADR 0009](adr/0009-acp-agents-rule-on-their-own-commands.md)）。Agent 报告什么就列什么，不做筛选；选中后，`/名字 参数` 作为提示词的开头发给 Agent，由它执行。清单只能从会话里拿到：还没有原生会话时，打出 `/` 会先启动这个会话的进程（Cursor 启动较慢，第一次要等一会儿）。Agent 在会话启动后 5 秒内没有报告的，按没有命令处理，之后报告了再更新。ACP 没有上下文重置的事件，清空上下文的命令不会在时间线上画重置分隔线。 |
| 登录 | 登录、模型供应商和工具权限规则由本机 Agent 管理。任何 ACP Agent 在启动会话或一轮对话中返回 `-32000`（ACP 的 `auth_required`）时，aibo 按未登录处理：提示先登录，消息不发出。只有预置 Cursor 能事先检查登录状态。 |
| 其他操作 | 通用适配器暂不提供手动压缩、外部目录授权。 |

## 验证

Windows 上可在 PowerShell 运行以下契约测试。测试使用临时工作区、OpenCode 数据目录和合成消息，调用本机 OpenCode 的可用模型。若 Git Bash 位于非默认目录，可设置 `OPENCODE_GIT_BASH_PATH`。`AIBO_OPENCODE` 可选，用于指定程序的绝对路径。

```powershell
$env:AIBO_CONTRACT = "1"
$env:CGO_ENABLED = "0"
go test ./internal/contract -run '^TestContractOpenCode$' -count=1 -v
```

`TestContractOpenCodeSettings` 不发消息，只切换模型、推理强度和模式，再在新进程里续接，检查设置是否保留。默认使用 OpenCode 2.4.2 的免费模型 `opencode/deepseek-v4.1-flash-free`，它支持 `low` 和 `high`。可用 `AIBO_OPENCODE_EFFORT_MODEL` 指定其他模型。

Cursor CLI 的契约测试同样在 `AIBO_CONTRACT=1` 下运行，找不到或未登录时跳过。测试把 Cursor 的设置目录（`CURSOR_CONFIG_DIR`）换成临时目录，不改你自己的 `~/.cursor/cli-config.json`，结束时检查它没有变；登录状态不受影响。`TestContractCursorSettings` 不发消息，检查模型和模式列表、探测会话不留痕迹、切换模型（`AIBO_CURSOR_EFFORT_MODEL`，默认 `claude-opus-5-5`）、推理强度和模式。`TestContractCursor` 用 Auto 发几轮消息，**会用掉你的 Cursor 额度**：读文件、经 MCP 读引用、批准和拒绝 shell 命令、重启后续聊。`TestContractCursorCommands` 在工作区里放一个项目命令（`.cursor/commands/probe-hello.md`），检查它出现在命令清单里，并且发出 `/probe-hello` 后由 Cursor 执行，也会用掉一轮额度。网络很差时启动仍可能超时，重跑即可。

```powershell
$env:AIBO_CONTRACT = "1"
$env:CGO_ENABLED = "0"
go test ./internal/contract -run '^TestContractCursor' -count=1 -v -timeout 20m
```

Windows Cursor CLI 2026.11.22 已用这两个测试验证。

`TestContractACPFallback*` 检查 OpenCode 和 Cursor 在三种协议设置下的表现：只用 v2 时报告版本不匹配，默认和自动设置都以 v1 启动。测试不发消息。Agent 开始支持 v2 后会跳过，这时需要另行验收 v2。

```powershell
$env:AIBO_CONTRACT = "1"
go test ./internal/contract -run ContractACPFallback -count=1 -v -timeout 20m
```

`TestContractACPFileChanges` 让 OpenCode 和 Cursor 各改一个文件、新建一个文件，检查改动和差异，**会用掉一轮额度**。OpenCode 这一项用你自己的 OpenCode 配置（登录和模型在里面），只在临时工作区里改文件。2026-11-28 在 Windows 上通过。

`AIBO_CONTRACT=1 go test ./internal/agent/acp -run TestContractOpenCodeFormHandshake` 对照 OpenCode 2.4.2 声明表单能力前后的握手记录，不发送提示词。记录保存在 `internal/agent/acp/testdata/opencode-2.4.2-form-initialize.jsonl`，两次响应相同。

Windows OpenCode 2.4.2 已用工作台契约验证对话、实际读取引用、同目录双会话隔离、批准、拒绝、等待审批时中断和重启续接。另一个只提供历史回放的测试程序通过 `agents.json` 登记，覆盖 `session/load`、字符串请求 ID 和进程异常退出。该程序用于验证协议差异，其他商用或开源 Agent 仍需各自的实机验收。[Windows 协议记录](../.scratch/agent-extensibility/research/opencode-windows.md) · [macOS OpenCode 1.19.6 协议记录](../.scratch/agent-extensibility/research/opencode-local.md) · [ACP 会话协议](https://agentclientprotocol.com/protocol/v1/session-setup)
