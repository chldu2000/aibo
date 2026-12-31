# 隔离读取 ACP 会话回放

Status: ready-for-agent
Blocked by: 01

## 实施范围

按登记项探测 session/list 和 loadSession。独立连接执行 session/load，仅收集目标会话响应前的回放，合并分块，关联工具结果，失败丢弃并关闭连接。

## 验收条件

- 用 OpenCode 和 Cursor 录制样本验证非空回放、工具成功与失败、跨会话事件、超时和权限请求。正常恢复仍抑制旧消息。
- 不调用 session/new 探测历史。验证加载前后内容、列表和配置，未知实现不能保证只读时禁用并解释。仅能加载时支持手填 ID。

依据[历史会话导入提案](../spec.md)。完成时在本文件记录实现、测试结果与未验证事项。

## Comments
