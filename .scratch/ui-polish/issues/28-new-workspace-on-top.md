# 28: 新添加的工作区排在上面

Status: resolved

**What to build:** 侧栏里新添加的工作区排在最上面，不用往下翻就能看到。

现状：
- 工作台 `Workspaces` 按添加先后返回（`internal/workbench/workbench.go:484`）。
- 存储按 `created_at, rowid` 读出（`internal/store/store.go:274`）。
- 新工作区排在最后。移除后再添加的工作区沿用原来的行，也回到原来的位置（`AddWorkspace` 里的 “Added again” 分支）。

- [x] `workspaces` 表加一列顺序（如 `position INTEGER`），迁移时现有工作区按添加时间倒序编号，也就是最新的在上
- [x] `Workspaces` 按这一列返回；`AddWorkspace` 新建时排到最上面
- [x] 移除后再添加的工作区也排到最上面（这算“新添加”）
- [x] 测试（工作台）：依次添加 A、B、C，顺序是 C、B、A；移除 A 再添加，顺序是 A、C、B；重开工作台后顺序不变

## 说明

- 这一列也是 29 手动排序要用的，所以不直接改成 `ORDER BY created_at DESC`。
- 顺序属于工作台数据，放在 store 里，多个窗口共享。不用 `Pref`。

## 实现说明

- 第 12 版迁移给 `workspaces` 加上 `position`。已有工作区按 `created_at` 倒序编号，时间相同的按 `rowid` 倒序。存储层的 `Workspaces` 按 `position` 升序读出。
- 存储层的 `AddWorkspace` 和 `ReaddWorkspace` 都在写入时分配比当前最小值更小的位置。工作台在写入成功后把该工作区放到内存列表的开头，侧栏沿用这一顺序。重新添加时沿用原工作区 ID，之前的会话保持归档。
- `checkWorkspaces` 按路径对应目录检查结果，避免检查期间列表顺序变化导致结果被跳过。
- `TestWorkspaceOrder` 使用假 Agent 和固定时钟，验证依次添加 A、B、C 后的顺序为 C、B、A，移除并重新添加 A 后为 A、C、B，并验证工作区 ID 和重开后的顺序。
- `TestWorkspacePositionUpgrade` 通过 `OpenVersion` 创建第 11 版数据库，验证升级后的时间排序、同一时间的次序和移除状态。`TestBackupBeforeUpgrade` 验证升级前的备份保留旧数据和版本。`TestLevelsBecomeModes` 固定使用第 9 版，继续覆盖原有迁移。
- `TestSidebarManagement` 用 MyGo Tester 模拟拖入文件夹，比较侧栏标题的纵坐标，确认新工作区显示在已有工作区上方。
- 新建会话的工作区选择器也沿用工作台顺序。`TestNewSessionKeys` 按新的顺序验证上下键选择工作区和回车创建会话。

## 没有验证

- 未在真实桌面窗口手动验证系统文件管理器拖入文件夹后的视觉效果，也未手动验证多个窗口同时打开时侧栏的刷新。
