# 29: 拖动工作区排序

Status: ready-for-agent
Blocked by: 28

**What to build:** 用户可以在侧栏里拖动工作区分组的标题来调整顺序，重启后保持。

现状：工作区的顺序只由添加时间决定，想换顺序只能移除后再添加。

- [ ] 工作台加 `MoveWorkspace(id string, before string)` 一类的接口：把工作区移到另一个工作区前面，`before` 为空时移到最后；改写 28 加的顺序列，然后 `notify`
- [ ] 侧栏：工作区标题行 `.Drag(workspaceDrag{id})`，每个分组 `ui.Drop[workspaceDrag]` 接收、`ui.DragOver[workspaceDrag]` 在分组上沿画插入线，松开后调用上面的接口；拖动中的标题用 `Dragging()` 调暗
- [ ] 往上拖放在目标分组前面，往下拖放在目标分组后面（按两者原来的先后判断，或者按指针在目标的上半还是下半）
- [ ] 折叠的分组也能拖；标题里的箭头和名字是按钮，按下不动仍然是点击（折叠或展开，17），新建会话按钮同理
- [ ] 不用鼠标的办法：工作区标题的右键菜单加“上移”“下移”，在最上和最下时禁用。文案进 `locales/`，两种语言都写
- [ ] 测试（工作台）：A、B、C 把 C 移到 A 前面，得到 C、A、B；重开后不变；移到自己前面不变
- [ ] 测试（Tester）：用 `Press`、`Move`、`Release` 把第三个分组拖到第一个上面，顺序跟着变；按下不动松开仍然折叠；用菜单“下移”调整顺序
- [ ] 测试（Tester）：拖动中按 Escape 取消，顺序不变

## 用 MyGO 的拖放

项目现在锁定的 MyGO（`v0.10.1-0.20261119165701`）已经有窗口内的拖放，不用升级。最新的 main（`v0.11.2-0.20261202085512`）在这部分只多了 `ListState.DragLabel`，这里用不到。文档在模块的 `docs/ui/drag-and-drop.md` 和 `docs/ui/list.md#reordering`。

- `Element.Drag(value)`：指针移动几个 DIP 后开始拖动，一个半透明的副本跟着指针走，这次按下不再算点击。按钮在拖动元素里面时，不动就是点击，动了就是拖动。
- `ui.Drop[T](e)`、`ui.DragOver[T](e)`：接收值、显示悬停；指针下最内层接受这个类型的元素拿到值。
- 滚动容器在拖动靠近上下边缘时会自动滚动；Escape 取消拖动。
- `ListState.Reorder` 是现成的列表排序，自带插入线。但侧栏不是 `ui.List`：它是 `ui.Scroll` 里套的 `Column`，分组里还有“显示更多”和“已归档”（`internal/shell/sidebar.go:173`）。改成 `List` 的改动太大，所以用 `Drag`/`Drop`，插入线自己画。
- MyGO 自己的 `TestListReorder`、`dragdrop_test.go` 就是用 Tester 的 `Press`/`Move`/`Release` 测拖放的，所以拖动可以写自动测试。`chrome_test.go:333` 说 Tester 不显示拖动，指的是拖动窗口，和这里无关。真机上仍要看一眼插入线和自动滚动。
