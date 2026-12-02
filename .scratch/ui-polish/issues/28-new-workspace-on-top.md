# 28: 新添加的工作区排在上面

Status: ready-for-agent

**What to build:** 侧栏里新添加的工作区排在最上面，不用往下翻就能看到。

现状：
- 工作台 `Workspaces` 按添加先后返回（`internal/workbench/workbench.go:484`）。
- 存储按 `created_at, rowid` 读出（`internal/store/store.go:274`）。
- 新工作区排在最后。移除后再添加的工作区沿用原来的行，也回到原来的位置（`AddWorkspace` 里的 “Added again” 分支）。

- [ ] `workspaces` 表加一列顺序（如 `position INTEGER`），迁移时现有工作区按添加时间倒序编号，也就是最新的在上
- [ ] `Workspaces` 按这一列返回；`AddWorkspace` 新建时排到最上面
- [ ] 移除后再添加的工作区也排到最上面（这算“新添加”）
- [ ] 测试（工作台）：依次添加 A、B、C，顺序是 C、B、A；移除 A 再添加，顺序是 A、C、B；重开工作台后顺序不变

## 说明

- 这一列也是 29 手动排序要用的，所以不直接改成 `ORDER BY created_at DESC`。
- 顺序属于工作台数据，放在 store 里，多个窗口共享。不用 `Pref`。
