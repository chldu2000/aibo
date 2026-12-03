# 38: “权限模式”改称“模式”

**What to build:** 按 ADR 0012，把代码、界面文字和文档里的“权限模式 / permission mode”改成“模式 / mode”。行为不变。

**Status:** ready-for-agent

## 范围

- **代码**：`agent.PermissionMode` → `agent.Mode`，以及以它为名的变量、函数、注释。涉及 `internal/agent`（`agent.go`、`commands.go`、`fake/`、`claude/`、`codex/`、`acp/`）、`internal/model/model.go`、`internal/workbench`、`internal/shell`、`internal/store/store.go`（只改注释），和它们的测试、`internal/contract` 的契约测试。用 `grep -rn "PermissionMode\|permission mode\|权限模式"` 找全。
- **界面文字**：`locales/zh-Hans.json`、`locales/en.json` 里的“权限模式 / permission mode”（`errPickMode`、`errNoSuchMode`、`defaultModes`、`defaultModeOf`、`detailMode`、`modeSelect`、`modeTip`、`modeLabel`、`modesOf`、`modeFailed` 等）改成“模式 / mode”。改完用 `mygo generate` 重新生成 `locales/catalog_gen.go`，不要手改。外壳测试里点击、查找的文字（如 `"权限模式：Ask"`）跟着改。
- **文档**：`docs/acp-agents.md`；ADR 0005、0009 里的提法。ADR 0003 是历史记录，正文不改（状态行已注明被 0012 取代）。

## 不改

- 数据库：会话的模式 ID 存在 `approval_level` 列，列名和迁移不动。
- 各家 Agent 自己的叫法：Claude Code 的 `set_permission_mode`、`--permission-mode`、`bypassPermissions`，Codex 的 `/permissions` 等协议字段和模式 ID 原样保留。
- 模式的名称和说明（Agent 自己的文字，ADR 0005）。

## 步骤

- [ ] 代码改名，`go build ./...` 通过
- [ ] locales 改文字，重新生成 catalog
- [ ] 测试里的文字跟着改
- [ ] 文档改提法
- [ ] `scripts/check.sh` 通过；`grep -rn "PermissionMode\|权限模式" internal locales docs` 只剩 ADR 0003 和 0012 里的历史提法
- [ ] 打开 aibo 看一眼：输入框的模式菜单、会话详情、设置里的“新会话的默认模式”文字都已改

## Comments
