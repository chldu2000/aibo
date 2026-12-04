# 37 Codex 的协作模式与提问

2026-12-04，Windows，codex-cli 0.172.0。探测程序沿用工单 35 的 stdio 握手，每次新建临时工作目录，使用只读沙箱、`gpt-6.2-sol`、`low`，关闭 `default_mode_request_user_input`。日志中 `>>` 为客户端发送，普通 JSON 行为服务器输出，`!!` 为 stderr。`## rollout` 行只在能从该探测线程的本地记录匹配到工具输出时追加。写日志前遮盖邮件地址和凭据。

使用本机默认 Codex 配置目录启动时收到 Windows 的拒绝访问错误。临时 `CODEX_HOME` 可以启动 app-server，但随后 Responses WebSocket 的 TLS 验证报 `UnknownIssuer`，HTTP 回退也连不上。用主动中断的回合实测了预设和模式切换。需要模型输出的各组日志只记录了连接失败。下文另外引用同版本源码说明服务端行为。 [模式日志](37-probes/settings.jsonl) [模型连接日志](37-probes/lifecycle.jsonl)

## 1. 列出预设

实测请求和响应如下。省略 `params` 时收到 `-32600`，消息为 ``Invalid request: missing field `params```。 [settings.jsonl 第 6–9 行](37-probes/settings.jsonl#L6)

```json
{"id":3,"method":"collaborationMode/list","params":{}}
{"id":3,"result":{"data":[{"name":"Plan","mode":"plan","model":null,"reasoning_effort":"medium"},{"name":"Default","mode":"default","model":null,"reasoning_effort":null}]}}
```

用同一安装版本的 `codex app-server generate-json-schema --experimental --out <目录>` 生成 schema，并与去掉 `--experimental` 的结果对照。请求列表和在 `turn/start` 传模式时，握手发送 `initialize.params.capabilities.experimentalApi: true`。

| 生成的类型 | 字段 |
|---|---|
| `CollaborationModeListParams` | 空对象 |
| `CollaborationModeListResponse` | 必填 `data: CollaborationModeMask[]` |
| `CollaborationModeMask` | 必填 `name: string`。可省略或为 null 的字段有 `mode`、`model`、`reasoning_effort`。无 `developer_instructions` 字段 |
| `TurnStartParams.collaborationMode` | 可省略或为 null，非空时为 `CollaborationMode` |
| `CollaborationMode` | 必填 `mode`（`"plan"` 或 `"default"`）和 `settings` |
| `Settings` | 必填 `model: string`。可省略或为 null 的 `reasoning_effort`（非空字符串）与 `developer_instructions`（字符串） |

嵌套的字段使用 snake_case。`developer_instructions: null` 选用该模式内置指令。传 `collaborationMode` 时，其设置优先于同轮的模型、推理强度和开发者指令设置。Plan 预设建议 `medium`，实际探测显式传 `low`。下例是第一轮请求里实际传入的字段。 [settings.jsonl 第 15 行](37-probes/settings.jsonl#L15)

```json
{
  "collaborationMode": {
    "mode": "plan",
    "settings": {
      "model": "gpt-6.2-sol",
      "reasoning_effort": "low",
      "developer_instructions": null
    }
  }
}
```

## 2. 报告、保留和切换模式

同一 app-server、同一 thread 连续开三轮。为避开模型连接问题，每轮在 `userMessage` 完成后主动中断。下面几个状态都是服务端报告，三轮都没有模型回复。 [settings.jsonl](37-probes/settings.jsonl)

| 操作 | 实际行为 |
|---|---|
| `turn/start` 显式传 `plan` | `thread/settings/updated.params.threadSettings.collaborationMode` 为 `plan`，带模型、`low` 和完整的内置 Plan 指令。这条通知在本次 `turn/start` 的响应之前到达。 [第 15–17 行](37-probes/settings.jsonl#L15) |
| 第一轮结束后 `thread/read`，传 `includeTurns: true` | 响应为 `{thread,readState}`，没有当前模式字段。 [第 29–32 行](37-probes/settings.jsonl#L29) |
| 下一轮省略 `collaborationMode`，结束后 `thread/resume` | 第二轮没有新的 settings 通知。原 app-server 的 `thread/resume.result.collaborationMode` 仍是 `plan`，值与第一轮一致。这里验证的是同进程保留。 [第 33–45 行](37-probes/settings.jsonl#L33) |
| 第三轮显式传 `"mode":"default"`，`settings` 仍传选定模型、`low` 和 null 指令 | settings 通知随即报告 `default`，`thread/resume` 也返回 `default`。省略参数不会起到这一步的作用。 [第 47–60 行](37-probes/settings.jsonl#L47) |

`ThreadSettingsUpdatedNotification` 的 `threadSettings` 含 `collaborationMode`，`ThreadResumeResponse` 有可选的顶层字段。`ThreadReadResponse` 和新建线程响应没有这个字段。生成的实验性 schema 另有 `thread/settings/update`，可给后续轮应用同形状的 `collaborationMode`，此次用的是工单已定的 `turn/start` 路径。通知仅在设置变化时发出。 [0.172.0 的设置通知实现](https://github.com/openai/codex/blob/rust-v0.172.0/codex-rs/app-server/src/bespoke_event_handling.rs#L1310-L1334)

## 3. 计划交付与退出

本机模式通知里的内置 Plan 指令要求模型将正式方案放进单独的 `<proposed_plan>` 块，并明确描述用户可切出 Plan 后请求实施，或留在 Plan 继续修改。0.172.0 schema 把这个方案定义为 `type: "plan"` 的线程条目，流式事件为 `item/plan/delta`。下面是 schema 形状示意，ID、时间和正文为占位值。模型连接失败，因此这组没有方案条目或审批请求的实测记录。 [内置指令](37-probes/settings.jsonl#L16) [lifecycle.jsonl](37-probes/lifecycle.jsonl)

```json
{"method":"item/started","params":{"threadId":"T","turnId":"U","item":{"type":"plan","id":"P","text":"","startedAtMs":1000,"completedAtMs":null},"startedAtMs":1000}}
{"method":"item/plan/delta","params":{"threadId":"T","turnId":"U","itemId":"P","delta":"# Plan\n"}}
{"method":"item/completed","params":{"threadId":"T","turnId":"U","item":{"type":"plan","id":"P","text":"# Plan\nComplete Markdown","startedAtMs":1000,"completedAtMs":2000},"contentTokenCount":null,"completedAtMs":2000}}
```

`PlanThreadItem` 的 payload 字段是 `type`、`id`、`text`。通用 `ThreadItem` 将可空的起止时间平铺在 `item` 内，两个通知也各有外层时间。通知可附 `emittedAtMs`。以 `item/completed` 的 `text` 为准，拼接出的 delta 可能不同。aibo 的 `parse.go` 已将完成的计划正文发布为 `ReplyDone`，`notices.go` 认识 delta 并等完整条目。 [parse.go](../../../internal/agent/codex/parse.go#L309) [notices.go](../../../internal/agent/codex/notices.go#L17)

`turn/plan/updated` 由 `update_plan` 更新工作清单，现有适配器转成 `PlanUpdated`。0.172.0 的处理函数在 Plan 协作模式下拒绝调用该工具。schema 的状态枚举是 `pending`、`inProgress`、`completed`，`explanation` 可省略或为 null。 [update_plan handler](https://github.com/openai/codex/blob/rust-v0.172.0/codex-rs/core/src/tools/handlers/plan.rs#L80-L89) [app-server 的清单通知](https://github.com/openai/codex/blob/rust-v0.172.0/codex-rs/app-server/src/bespoke_event_handling.rs#L1378-L1397) [parse.go](../../../internal/agent/codex/parse.go#L246)

```json
{"method":"turn/plan/updated","params":{"threadId":"T","turnId":"U","explanation":null,"plan":[{"step":"Implement flag","status":"inProgress"}]}}
```

`ServerRequest` schema 中无对应 ExitPlanMode 的审批请求。另有实验性的客户端请求 `thread/prepareApprovedPlan`，参数为 `{threadId,markdown,attachmentPath?}`，返回 `{prompt}`，用于为新线程首轮准备已批准方案。同线程继续时，协议和内置指令支持在下一轮显式选 `default` 并发送实施指令。模型生成方案后按这个流程继续仍待实测。 [内置指令](37-probes/settings.jsonl#L16) [显式切回 default](37-probes/settings.jsonl#L47)

## 4. 拒绝回答与中断

四组都在收到真实的 `item/tool/requestUserInput` 后才执行对应动作。当前模型连接失败，四份日志里都没有这个请求，因而没有相应的出站回答、模型后续措辞或该请求的终态。工单 35 的同版本成功回答可作对照，显示 `serverRequest/resolved` 后同轮继续并正常完成。 [35 的成功问答日志](35-probes/codex_ask_plan.jsonl#L38)

以下为 **0.172.0 源码推导**。a、b 和 c 的合法或回退结果会作为成功的工具输出序列化给模型，模型可以继续当前轮。表中的「继续」仅描述处理路径，实际模型的回复和最终状态仍待实测。

| 用例与日志 | 拟发给 app-server 的 JSON 形状 | 服务端路径与模型工具输出 |
|---|---|---|
| a. [空映射](37-probes/empty_map.jsonl) | `{"id":0,"result":{"answers":{}}}` | 解析为合法应答，工具输出 `{"answers":{}}`。成功分支没有对应的错误日志。 |
| b. [逐题空列表](37-probes/empty_lists.jsonl) | `{"id":0,"result":{"answers":{"color":{"answers":[]},"pets":{"answers":[]}}}}` | 保留题目键与空列表，按该结构给模型。成功分支没有对应的错误日志。 |
| c. [JSON-RPC 错误](37-probes/rpc_error.jsonl) | `{"id":0,"error":{"code":-32000,"message":"Probe: user declined to answer"}}` | 记录 `request failed with client error`，提交空映射回退。模型收到与 a 相同的工具结果，错误消息留在服务端诊断日志。 |
| d. [挂起后中断](37-probes/interrupt.jsonl) | 保留请求 ID 未答，另发 `turn/interrupt`，参数为 `{threadId,turnId}` | 源码在回合中断时撤销挂起的服务器请求，生成 `serverRequest/resolved`，遇到内部 `turnTransition` 原因时结束处理，无普通 client-error 日志或空映射回退。中断路径回 `{}` 并以 `turn/completed.status: "interrupted"` 结束。该路径不继续等待模型给本轮最终回复。 |

服务端响应处理用当前回合 ID 提交回答，工具处理把整个响应以 JSON 字符串传回。通用中断的 `{}` 和 `interrupted` 已在 settings 探测捕获，当时没有待回答的问题。 [应答处理](https://github.com/openai/codex/blob/rust-v0.172.0/codex-rs/app-server/src/bespoke_event_handling.rs#L1689-L1765) [工具输出](https://github.com/openai/codex/blob/rust-v0.172.0/codex-rs/core/src/tools/handlers/request_user_input.rs#L79-L93) [中断与挂起请求清理](https://github.com/openai/codex/blob/rust-v0.172.0/codex-rs/app-server/src/bespoke_event_handling.rs#L154-L167) [内部清理原因](https://github.com/openai/codex/blob/rust-v0.172.0/codex-rs/app-server/src/outgoing_message.rs#L231-L245) [中断响应](37-probes/settings.jsonl#L26)

## 5. isSecret

探测要求模型用 `isSecret: true` 和两个选项询问合成测试口令，并准备回空映射。未收到提问，因此没有捕获到真实的 `isSecret: true` 请求。工单 35 的真实请求包含 `isSecret: false`，形状如下，ID 与正文为占位值。 [secret.jsonl](37-probes/secret.jsonl) [35 的真实请求](35-probes/codex_ask_plan.jsonl#L38)

```json
{"id":0,"method":"item/tool/requestUserInput","params":{"threadId":"T","turnId":"U","itemId":"call_X","questions":[{"id":"demo","header":"Test","question":"Choose a test option","isOther":true,"isSecret":false,"options":[{"label":"Enter placeholder","description":"Use synthetic data"},{"label":"Skip","description":"Leave it empty"}]}],"isBlocking":true,"autoResolutionMs":null}}
```

APP 协议中的 `isSecret` 是布尔字段，桥接代码会透传其值。0.172.0 的模型工具 schema 只宣传 `id`、`header`、`question`、`options`，并限制额外属性。解析结构接受 `isSecret` 且缺省为 false，归一化会令 `isOther: true` 并拒绝没有选项的模型调用。因此协议能表达秘密题和空选项，实际模型工具的选项要求更窄。 [模型工具 schema 与归一化](https://github.com/openai/codex/blob/rust-v0.172.0/codex-rs/core/src/tools/handlers/request_user_input_spec.rs#L34-L110) [参数解析](https://github.com/openai/codex/blob/rust-v0.172.0/codex-rs/protocol/src/request_user_input.rs#L12-L27) [app-server 字段映射](https://github.com/openai/codex/blob/rust-v0.172.0/codex-rs/app-server/src/bespoke_event_handling.rs#L869-L900)

## 复跑

在正常登录且可访问模型的 PowerShell 中，从仓库根目录运行。使用本机 npm 安装的原生二进制，因为 Go 直接启动 Windows 的 `codex.cmd` 包装器不可靠。每个用例覆盖同名日志。`settings` 只验证协议状态，可在同一个循环中加入。

```powershell
$probeRoot = '.scratch/aibo-v1-followups/research/37-probes'
$codexExe = (Get-ChildItem "$env:LOCALAPPDATA/nvs/default/node_modules/@openai/codex" -Recurse -Filter codex.exe | Select-Object -First 1).FullName
& $codexExe --version
foreach ($name in 'lifecycle', 'empty_map', 'empty_lists', 'rpc_error', 'interrupt', 'secret') {
    go run "./$probeRoot/$name" "$probeRoot/$name.jsonl" $codexExe
}
```

## 建议

- **结束 Plan**。用现有 `plan` 完成条目展示正式方案，留在 Plan 可以继续修订。用户选择开始实施时，显式切为 `default` 并发送下一轮。协议层无需增加审批回复。用 settings 通知和 resume 响应同步界面，切换时保留用户已选的模型与推理强度。
- **拒绝回答**。首选 `{"answers":{}}` 结束问题卡并让 Codex 继续。回合停止则调用 `turn/interrupt`，清理该回合未答的卡片和请求 ID。以实测补齐模型收到空答复后的续话和挂起请求的清理顺序。
- **秘密题**。继续支持 `isSecret` 的遮盖，并从 aibo 日志排除秘密答案。协议只传一个标志，已提交的文本仍会作为工具结果给 Codex 模型。

## 实测补充（2026-12-04，沙箱外复跑）

上文第 3–5 节写于模型连不上的时候。之后在沙箱外用本机登录的 Codex（codex-cli 0.172.0，gpt-6.2-sol，推理强度 low）把六组探测都跑通了，日志覆盖原文件。结论以这里为准：

- **计划的交付**（[lifecycle.jsonl](37-probes/lifecycle.jsonl)）：plan 模式的第一轮流式发出 `item/plan/delta`，最后 `item/completed` 带完整的 `type: "plan"` 条目（Markdown 正文），然后 `turn/completed`。整个过程没有任何服务器请求，也就没有类似 ExitPlanMode 的审批。
- **模式的保留与切回**（同上）：第二轮 `turn/start` 不带 `collaborationMode`，仍是 plan，模型照常发出 `item/tool/requestUserInput`。第三轮显式带 `mode: "default"`，模型回答 `TOOL_UNAVAILABLE`，说明已经切回。`thread/settings/updated` 在切换时出现。
- **拒绝回答**：
  - a. `{"answers":{}}`（[empty_map.jsonl](37-probes/empty_map.jsonl)）：模型收到的工具结果是 `{"answers":{}}`，回合正常结束（`turn/completed`）。
  - b. 每题空列表（[empty_lists.jsonl](37-probes/empty_lists.jsonl)）：模型原样收到 `{"answers":{"color":{"answers":[]},…}}`，回合正常结束。
  - c. JSON-RPC 错误 `-32000`（[rpc_error.jsonl](37-probes/rpc_error.jsonl)）：Codex 不把错误交给模型，模型收到的也是 `{"answers":{}}`，回合正常结束。错误信息丢失。
  - d. 不回答，直接 `turn/interrupt`（[interrupt.jsonl](37-probes/interrupt.jsonl)）：Codex 自己发 `serverRequest/resolved` 撤销挂起的请求，回合以 interrupted 结束。客户端不用再回这个请求。
- **isSecret**（[secret.jsonl](37-probes/secret.jsonl)）：模型照做提问，但请求里 `isSecret: false`。模型自己说“工具 schema 里没有 `isSecret` 字段”。也就是说，在 0.172.0 里模型无法提出保密问题，`isSecret` 恒为 false。
- 另见：模型会自己给选项加“(Recommended)”（rpc_error、secret 两组），回答时要原样带回标签。

结论：拒绝回答时回 `{"answers":{}}`，效果和 JSON-RPC 错误相同，而且更符合 schema；中断时 aibo 不用回答挂起的请求，只需清掉自己的问题卡。计划结束不需要审批，用户切回 default 发下一轮即可。
