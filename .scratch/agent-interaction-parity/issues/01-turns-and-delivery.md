# 01: 轮次归属、递交状态、结束原因与能力声明

Status: ready-for-human

**What to build:** [规格](../spec.md)的 P0.1。为队列和插话打底，不含队列、插话和新界面。

- [x] 消息写明所属轮次，旧会话沿用原分组
- [x] 用户消息记录递交状态和确认依据
- [x] 轮次记录结束原因和 Agent 的原话，只有“完成”算成功
- [x] 适配器可选声明各类输入的能力，缺失按不支持处理
- [x] 术语表

## 实现说明

- `internal/agent/turns.go`：`EndReason`、`Delivered` 事件、`UndeliveredError`、`InputDeclarer`。零值一律是“未知”或“不支持”。
- `internal/store`：追加第 17 个迁移（`turns` 表，`messages` 的 `turn_id`、`delivery`、`delivery_by`）。轮次和起始消息在同一个事务里写入。
- `internal/workbench/delivery.go`：`Turns`、`InputSupport`，以及递交状态的变化。启动时，上次没结束的轮次记为未知；其中未确认的消息记为结果未知。
- 重试沿用原轮次，只保留最后一次的结束原因。旧消息重试时，从它开始的那一组补上轮次。
- 轮次报告完成，但中途报过错，记为失败。
- `internal/shell/selection.go`：选择整轮、最近几轮，改用 `model.TurnGroups`。

### 结束原因的映射

| | 完成 | 取消 | 受限 | 拒绝 | 失败 | 未知 |
| --- | --- | --- | --- | --- | --- | --- |
| ACP v1 | `end_turn` | `cancelled` | `max_tokens`、`max_turn_requests` | `refusal` | 错误响应 | 缺失、其他值、进程退出 |
| Claude Code | `completed`、`success` | `aborted_*`，或 aibo 要求停止 | `max_turns`、`error_max_turns`、`error_max_budget_usd`、`max_tokens` | `refusal` | 其他 `is_error`、未登录 | 其他值、进程退出 |
| Codex | `completed` | `interrupted` | `contextWindowExceeded`、`usageLimitExceeded` | 无 | 其他 `failed`、未登录 | 其他值、进程退出 |

### 能力声明

只有 Codex 声明了“接收确认”，依据是 `turn/start`、`review/start`、`thread/start` 的响应。Claude Code 和 ACP 没有声明，消息停在“已递交”。运行中提交、插话、优先发送、幂等重试，各适配器都没有声明。

## 没有验证

- 没有跑契约测试（`AIBO_CONTRACT=1`）。
- 有真实抓取数据的只有：ACP 的 `end_turn`、`cancelled`，Claude Code 的 `completed`、`aborted_streaming`，Codex 的 `completed`、`interrupted`。其余映射按协议文档写成，测试数据是手写的。
- Codex 没有找到表示拒绝的状态，这类结果目前记为失败。

## 留给后面

- 界面还不显示递交状态和结束原因；受限、拒绝的轮次看起来和正常结束一样。
- `Turn.Succeeded` 是队列推进的判断条件，P0.2 接入队列时使用。
