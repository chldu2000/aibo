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

- [x] 代码改名，`go build ./...` 通过
- [x] locales 改文字，重新生成 catalog
- [x] 测试里的文字跟着改
- [x] 文档改提法
- [x] `scripts/check.sh` 通过；`grep -rn "PermissionMode\|权限模式" internal locales docs` 只剩 ADR 0003 和 0012 里的历史提法
- [ ] 打开 aibo 看一眼：输入框的模式菜单、会话详情、设置里的“新会话的默认模式”文字都已改

## Comments

已按 ADR 0012 将代码标识符、界面文案、测试查找文字和指定文档统一为“模式”，并用 `go tool mygo generate` 重新生成语言目录。Agent 协议、模式值和数据库结构照旧。

构建、格式检查、`go vet`、`staticcheck` 和常规测试通过。竞态测试只有 Windows 的 `TestCancelProbeTree` 失败，在未修改的 `HEAD` 上也复现。术语搜索仅命中 ADR 0003、0012 的历史表述和 Claude Code 命令输出样本（`commands.jsonl` 第 1、2 行）。输入框、会话详情和设置的实机检查留给审阅者。

验收（Claude，2026-12-04）：逐项看过 diff，纯改名：协议字段（`permissionMode`、`set_permission_mode`、`bypassPermissions`）、模式 ID、`approval_level` 都没动；`fake.Agent.Modes()` 通道因与新方法重名改为 `ModeChanges()`，`claude.Modes` 变量改为包内的 `modes`（包外无人引用）。在本机完整跑 `scripts/check.sh`（含 `-race`，用 `build/race-toolchain`）通过，`TestCancelProbeTree` 未复现失败，应是 Codex 沙箱里的现象。界面文字由外壳的 Tester 测试覆盖（“模式：Ask”“新会话的默认模式”、会话详情的“模式”），但没有实机打开 aibo 看过。
