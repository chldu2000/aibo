# 29: 拖动工作区排序

Status: resolved
Blocked by: 28

**What to build:** 用户可以在侧栏里拖动工作区分组的标题来调整顺序，重启后保持。

现状：工作区的顺序只由添加时间决定，想换顺序只能移除后再添加。

- [x] 工作台加 `MoveWorkspace(id string, before string)` 一类的接口：把工作区移到另一个工作区前面，`before` 为空时移到最后；改写 28 加的顺序列，然后 `notify`
- [x] 侧栏：工作区标题行 `.Drag(workspaceDrag{id})`，每个分组 `ui.Drop[workspaceDrag]` 接收、`ui.DragOver[workspaceDrag]` 在分组上沿画插入线，松开后调用上面的接口；拖动中的标题用 `Dragging()` 调暗
- [x] 往上拖放在目标分组前面，往下拖放在目标分组后面（按两者原来的先后判断，或者按指针在目标的上半还是下半）
- [x] 折叠的分组也能拖；标题里的箭头和名字是按钮，按下不动仍然是点击（折叠或展开，17），新建会话按钮同理
- [x] 不用鼠标的办法：工作区标题的右键菜单加“上移”“下移”，在最上和最下时禁用。文案进 `locales/`，两种语言都写
- [x] 测试（工作台）：A、B、C 把 C 移到 A 前面，得到 C、A、B；重开后不变；移到自己前面不变
- [x] 测试（Tester）：用 `Press`、`Move`、`Release` 把第三个分组拖到第一个上面，顺序跟着变；按下不动松开仍然折叠；用菜单“下移”调整顺序
- [x] 测试（Tester）：拖动中按 Escape 取消，顺序不变

## 用 MyGO 的拖放

项目现在锁定的 MyGO（`v0.10.1-0.20261119165701`）已经有窗口内的拖放，不用升级。最新的 main（`v0.11.2-0.20261202085512`）在这部分只多了 `ListState.DragLabel`，这里用不到。文档在模块的 `docs/ui/drag-and-drop.md` 和 `docs/ui/list.md#reordering`。

- `Element.Drag(value)`：指针移动几个 DIP 后开始拖动，一个半透明的副本跟着指针走，这次按下不再算点击。按钮在拖动元素里面时，不动就是点击，动了就是拖动。
- `ui.Drop[T](e)`、`ui.DragOver[T](e)`：接收值、显示悬停；指针下最内层接受这个类型的元素拿到值。
- 滚动容器在拖动靠近上下边缘时会自动滚动；Escape 取消拖动。
- `ListState.Reorder` 是现成的列表排序，自带插入线。但侧栏不是 `ui.List`：它是 `ui.Scroll` 里套的 `Column`，分组里还有“显示更多”和“已归档”（`internal/shell/sidebar.go:173`）。改成 `List` 的改动太大，所以用 `Drag`/`Drop`，插入线自己画。
- MyGO 自己的 `TestListReorder`、`dragdrop_test.go` 就是用 Tester 的 `Press`/`Move`/`Release` 测拖放的，所以拖动可以写自动测试。`chrome_test.go:333` 说 Tester 不显示拖动，指的是拖动窗口，和这里无关。真机上仍要看一眼插入线和自动滚动。

## 实现说明

- 工作台的 `MoveWorkspace(id, before)` 把工作区移到目标前面，`before` 为空时移到末尾。移到自己前面不改变顺序。存储层的 `SetWorkspaceOrder` 在同一个事务里改写第 12 版迁移加入的 `position`，提交成功后工作台才更新内存里的顺序，释放锁后通知订阅者。
- 侧栏标题行拖动 `workspaceDrag`，整个分组接收拖放。按源和目标的顺序判断插入位置，向上拖时在目标上沿画线，向下拖时在目标下沿画线。拖动中的原标题调暗。箭头和名称仍可点击折叠或展开，新建会话按钮仍可点击。
- 标题菜单增加“上移”和“下移”，首项禁用上移，末项禁用下移。用 Tab 聚焦标题按钮后，可以用菜单键或 Shift+F10 打开同一个菜单。新增文案写入英语和简体中文目录，并重新生成 `locales/catalog_gen.go`。
- `TestMoveWorkspace` 使用假 Agent，验证 A、B、C 中的 C 移到 A 前面后得到 C、A、B，订阅者读到新的顺序，重开后顺序保留。测试也覆盖移到自己前面、移到末尾，以及拒绝用已移除的工作区作为源或目标。
- `TestSidebarWorkspaceReorder` 用 Tester 验证按下不动会折叠，折叠的第三组可拖到第一组上方，向下拖会落在目标后面。测试也验证新建会话按钮能区分拖动和点击，并检查菜单移动、键盘打开菜单和首尾禁用。
- `TestSidebarWorkspaceDragEscape` 用 Tester 验证拖到目标上方后按 Escape，再松开指针，顺序和折叠状态没有变化。
- 已跑过通过 `OpenVersion` 构造旧库的 `TestWorkspacePositionUpgrade`、`TestBackupBeforeUpgrade` 和 `TestLevelsBecomeModes`。

## 没有验证

- 未在真实桌面窗口确认插入线、标题调暗和拖动预览的视觉效果，或拖到侧栏边缘时的自动滚动。
- 未手动确认多个窗口同时打开时的刷新。
- 未注入 SQLite 写入故障来测试事务回滚。
