# 固化 Claude Code 历史差异样本

Status: resolved
Blocked by: 无

## 实施范围

依据提案第二轮验证，用最小合成或脱敏 JSONL 和预期消息序列建立契约样本。单列主线选择、并行工具、压缩保留段、元消息、排队消息和工具排序。调查顶层文件数与 SDK 列表数量不同的原因。

## 验收条件

- 记录 SDK 版本、对照方法和每个差异的处理预期。区分原始 UUID 与 SDK 合成消息，不能通过统一过滤或重排来消除差异。
- 验证样本不含真实正文、路径、凭据和原生 ID。常规测试无需 Node 或实际账号，无法复现的差异注明风险和拒绝导入条件。

依据[历史会话导入提案](../spec.md)。完成时在本文件记录实现、测试结果与未验证事项。

## Comments

### 实现说明（2026-12-31）

样本在 `internal/agent/claude/testdata/history/`，共 19 份 JSONL，全部手写合成。`cases.json` 记录每份样本的预期，`history_samples_test.go` 校验样本。未实现读取器，任务 04 用 `historyCases` 和 `matches` 对照自己的结果。

**版本与对照方法**。Claude Code 2.1.358，TypeScript Agent SDK 0.3.358。样本依据提案中两轮验证的记录编写。复审时 Codex 用官方 SDK 0.3.358 逐份读取现有 19 份样本，每份放在隔离目录，只替换 `cwd`。`cases.json` 的 `listed` 和 `sdkOrder` 是这次实测的结果，`parentChain` 只在与 `sdkOrder` 不同时填写。

**SDK 实测**（2026-12-31，数字为原文件行号）

| 样本 | 列出 | SDK 返回的消息 | aibo 的处理 |
| --- | --- | --- | --- |
| `linear` | 是 | 1、2、3、4 | 导入 |
| `fork`、`fork-older-timestamp` | 是 | 1、5 | 导入 |
| `sidechain` | 是 | 1、2、3、4 | 导入 |
| `partial-tail` | 是 | 1、2、3、4 | 暂缓 |
| `missing-parent` | 是 | 5 | 拒绝 |
| `compact-cut` | 是 | 6、7 | 导入 |
| `parallel-tools` | 是 | 1、2、3、4、5、6 | 导入 |
| `abandoned-tools` | 是 | 1、6、7 | 导入 |
| `tool-order` | 是 | 1、2、3、5、4、6 | 导入 |
| `orphan-result` | 是 | 1、2、3、4 | 拒绝 |
| `cycle` | 是 | 空 | 拒绝 |
| `preserved-segment` | 是 | 6、3、4、7、8 | 导入 |
| `preserved-broken` | 是 | 1、2、5 | 拒绝 |
| `preserved-tools` | 是 | 9、3、4、6、5、7、10、11 | 导入 |
| `meta` | 是 | 1、3、4、5 | 导入 |
| `queued` | 是 | 1、3、5、7 | 导入 |
| `list-sidechain-only`、`list-no-messages` | 否 | 空 | 不列为候选 |

导入的样本，预期序列与 SDK 逐条相同。SDK 对损坏的输入仍会列出，多数还返回部分消息，aibo 不跟随，保留拒绝导入。

**差异的处理预期**

| 差异 | 样本 | 预期 |
| --- | --- | --- |
| 主线选择 | `linear`、`fork`、`fork-older-timestamp`、`sidechain` | 从文件中最后一条非侧链消息回溯，不看时间戳 |
| 未写完、断链、循环 | `partial-tail`、`missing-parent`、`cycle` | 未写完则重读，仍变化时暂缓；断链和循环拒绝导入 |
| 并行工具 | `parallel-tools`、`abandoned-tools` | 按 message.id、工具来源和 tool_use_id 补回当前分支的结果，不带回其他分支的 |
| 压缩 | `compact-cut`、`preserved-segment`、`preserved-broken` | 摘要单独标出，缺口可见；保留段接在 anchor 之后；tail 回不到 head 时拒绝导入 |
| 元消息 | `meta` | 只按 `isMeta` 判断，不看文字；父链照常经过它 |
| 排队消息 | `queued` | 只认有原始 UUID 的消息。SDK 合成的消息不导入，也不进入补导边界 |
| 工具排序 | `tool-order`、`preserved-tools`、`orphan-result` | 成员和顺序都固定为 SDK 实测的顺序，按 tool_use_id 配对，补导仍逐条按位置比较前缀，不为工具结果放宽；结果找不到调用时拒绝导入 |

测试要求每条消息要么在预期序列里，要么写明省略原因，并确认「只沿父链」「补回全部工具」「按文件顺序全取」「工具结果按文件顺序」「保留元消息」这几种统一做法都会被样本拦下。另有白名单检查样本里的每个字符串值，防止混入真实正文、路径、凭据或原生 ID。

**顶层文件 32 份、SDK 列表 30 份**。原因未确定。原先有两个假设：漏列的文件只有侧链消息，或没有任何对话消息。实测确认 SDK 不列出这两种形状（`list-sidechain-only`、`list-no-messages`），但 Codex 只读统计真实漏列的两份，按 ID 分别可读 201 条和 20 条，有匹配的 cwd，没有侧链，两个假设都排除。aibo 对这两种形状仍不列为候选。04 不能以 SDK 列表作为候选是否齐全的标准，按自己的规则枚举时可能比 SDK 多列；应记录跳过的数量和原因，不记录正文。

### 测试结果

验收通过。

### 没有验证

- 真实记录漏列两份的原因。
- 工具结果排序的通用规则。三份并行工具样本里，先返回的结果都既对应靠前的调用，又不在父链上，因此分不清 SDK 是按调用顺序排列，还是把父链外的结果插在前面。需要一份「靠前调用的结果在父链上」的样本才能区分，04 不应把其中一种当作已证实。
- `sourceToolAssistantUUID`、`isCompactSummary`、`logicalParentUuid` 和 `queue-operation` 行的写法没有在本任务中与 CLI 的真实输出核对，SDK 的结果也不能证明它用到了这些字段。保留段的键名（`headUuid`、`anchorUuid`、`tailUuid`）SDK 能识别。04 遇到不认识的保留段结构时应拒绝导入，不能当作没有保留段。
- 第二轮最后两份差异（少一条元消息、工具结果次序不同）只知道现象，不确定样本是否重现了同一成因。
- `queued` 没有重现 SDK 合成的排队消息。真实记录里那 6 条由哪些原始行合成、放在什么位置，仍不清楚。
- 样本只核对消息的选取和顺序，不覆盖完整正文、附件、长路径和大记录。

Codex 验收记录。 19 个合成样本与 SDK 0.3.358 对照，Go 样本测试通过。 提交前检查通过常规测试和 memprof，缺少 gcc，未运行竞态检测。
