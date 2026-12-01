# 20: Agent 启动慢时，界面不再无响应

**What to build:** 发消息、重试、压缩上下文时，如果要先启动 Agent，界面不等 Agent 启动完成，照常响应。

现状：会话没有运行中的原生会话时，发消息会先启动 Agent。启动用时长（Claude Code 最多等 1 分钟，ACP 最多 45 秒），这期间整个窗口无响应。

原因：外壳在主线程上同步调用工作台。

| 入口 | 调用 | 阻塞在 |
|---|---|---|
| 输入框 Enter、发送按钮（`internal/shell/view.go`） | `Shell.send` → `SendMessage` | `connect` → `agent.Agent.Start` |
| 未登录横幅的“重试”（`internal/shell/agents.go`） | `Retry` | 同上 |
| 会话菜单的“压缩上下文”（`internal/shell/sidebar.go`） | `Compact` | 同上 |
| 输入框里的 `/compact` 这类由控件处理的命令 | `SendMessage` → `control` → `Compact` | 同上 |

工作台在 `Start` 期间不持有 `w.mu`，没有违反并发规范；问题是主线程停在这些调用里，画不出下一帧。

**Status:** resolved

已定的设计（2026-12-01）：

1. 工作台把这三个操作各拆成两段：同步的受理（校验，把会话标成运行中）和其余部分（启动原生会话、记录消息、发送或压缩）。受理返回“其余部分”的函数。
2. 阻塞的 `SendMessage`、`Retry`、`Compact` 保持原来的行为：受理后就地运行其余部分。
3. 新增 `SendMessageAsync`、`RetryAsync`、`CompactAsync`：受理的错误同步返回；受理成功后，其余部分在另一个 goroutine 里运行，结束时调用 `done`。只有返回 nil 时才调用 `done`，外壳不会收到两次同一个错误。
4. 外壳改用异步版本，`done` 的结果经 `Shell.later` 交回主线程。
5. 发送时输入框立即清空；启动失败（这时什么都没记录）时，把文字、提及、附件和命令还回输入框。如果用户这期间已经输入了新内容，就不覆盖，只显示错误。

- [x] 假 Agent 的 `HoldStarts`：让 `Start` 一直等到放行，模拟启动慢的 Agent
- [x] 外壳测试复现：启动被挡住时按 Enter 或选“压缩上下文”，窗口冻结
- [x] 工作台：`SendMessage`、`Retry`、`Compact` 拆成受理和其余部分，加上异步版本
- [x] `/compact` 这类命令走控件时同样不等启动
- [x] 外壳：发送、重试、压缩改用异步版本，启动失败时还回文字
- [ ] 用真实的 Claude Code、Codex、ACP Agent 实测：冷启动期间窗口能拖动、能切换会话

## 实现说明

- 工作台：`accept`（`turns.go`）、`acceptRetry`（`lifecycle.go`）、`acceptCompact`（`workbench.go`）返回 `func() error`；`inBackground` 在 goroutine 里运行它并调用 `done`。`acceptControl`（`commands.go`）让 `/compact` 返回压缩的其余部分，其他控件仍然当场执行。`accept` 里关闭因 ReadDirs 要重启的旧原生会话，这一步也挪进了其余部分，`Close` 可能要等进程退出。
- 外壳：`Shell.send` 调用 `SendMessageAsync`；启动失败时由 `unsent` 还回文字（输入框为空时才还），`sendFailed` 统一处理“有自己横幅的错误不再弹提示”。“重试”和“压缩上下文”的后台错误也经 `s.later` 显示。
- 测试：
  - 外壳（`internal/shell/slow_start_test.go`）：按 Enter 或选菜单项后 3 秒内没有返回就判为冻结。改之前两个发送测试都在这里失败。
  - 工作台（`internal/workbench/slow_start_test.go`）：覆盖发送、校验错误不回调、启动失败、菜单和 `/compact` 两种压缩、重试。
  - 临时去掉“还回文字”那一行，以及把菜单改回阻塞的 `Compact`，相应的测试都按预期失败。
- 验证：`scripts/check.sh` 的 gofmt、vet、staticcheck、go test 都通过。`-race` 用 `build/race-toolchain/bin` 里的 gcc 跑 `internal/workbench`，通过。
- 没有验证：
  - 没有用真实 Agent 实测（清单最后一项）。
  - 启动期间点“停止”不起作用：这时还没有原生会话，`Stop` 什么都不做，要等启动完成或超时。
  - 启动期间关闭应用：以前主线程被卡住，`Close` 跑不到；现在可以了。后台的启动会因为工作台正在关闭而失败，没有专门写测试。
  - 其他控件命令（`/model`、`/permissions` 等）仍然当场执行。`/permissions` 要查模式列表（`PermissionModes`），对某些 Agent 可能要启动进程，没有检查。

## Comments
