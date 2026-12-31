# 定义历史读取能力与测试适配器

Status: resolved
Blocked by: 无

## 实施范围

在 internal/agent 增加可选历史接口，分开表达列举、按 ID 读取、恢复和归档支持。定义来源、目录、分页游标、版本、原生条目标识、缺口及运行状态。提供可取消的分批读取和可编排的 fake。

## 验收条件

- 未实现接口的 Agent 仍能启动。模拟只读、仅按 ID 读取、缺正文、需登录和分页中断，调用方能分别处理。
- 测试确认取消释放资源，读取不会发送提示词、注册工作台工具或申请权限。

依据[历史会话导入提案](../spec.md)。完成时在本文件记录实现、测试结果与未验证事项。

## 实现说明

- `internal/agent/history.go`：可选接口 `HistoryProvider`，用 `HistoryOf` 判断 Agent 是否实现。`HistorySupport` 分开声明列举、归档、按 ID 读取和恢复，`ReadUnsafe` 说明因不能保证只读而禁用读取。
- `ReadHistory` 用回调分批交出条目，返回前释放资源。只有错误为空才算读完，来源元数据和版本随结果返回，出错时调用方丢弃已收到的批次。版本不放进列表，因为 ACP 要读完整段回放才能得出。
- 工具调用与结果始终是两个条目，用 `ToolID` 关联，结果可以晚到或缺失。`StableID` 标明原生条目标识能否跨读取核对，Codex 的序号不应设置。缺口作为条目留在原位置。
- `HistorySource.Store` 仅在适配器确认多个入口共享身份空间时填写，默认按 Agent 或 ACP 登记项隔离。
- 需登录沿用 `ErrNotLoggedIn`，其他情况各有哨兵错误。回放期间 Agent 请求权限时返回 `ErrHistoryUnsafe`。
- `internal/agent/fake/history.go`：`SetHistory` 编排能力、分页、批次和错误，`HoldHistory` 模拟来源无响应，`OpenHistories` 检查资源释放。fake 原样交出目录，供 08 测试工作台的归属校验。

## 测试结果

验收通过。

## 没有验证

- 真实适配器尚未实现该接口。无提示词、无工具、无授权以及取消后关闭进程，目前只在 fake 上有测试，03 至 05 须各自验证。
- 目录比较规则、前缀比较和界面文案不在本任务内，分别由 08、06 和 10 处理。

## Comments

Codex 验收记录。 agent 与 fake 定向测试通过，包括取消释放和嵌套数据修改后重读。 提交前检查通过常规测试和 memprof，缺少 gcc，未运行竞态检测。
