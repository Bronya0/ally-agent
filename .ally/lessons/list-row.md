# ui.List 的 SelectionColor 会重置 RowStyle

MyGo v1.0.0-beta.13 的 `ListElement.SelectionColor`（以及 `SelectionTextColor`）内部会调用 `setRowStyle(l.rowStyle)`，而 `l.rowStyle` 只保存初始基础样式，不包含之后通过 `RowStyle(...)` 叠加的属性。链式调用先 `RowStyle` 后 `SelectionColor`，刚设好的 `Direction(Horizontal)`、`Gap`、`Padding`、`Align`、`Hover` 会全部丢失。

配合 `RowHeight(...)` 固定行高时，每行内容退回默认的竖向堆叠，多个文字挤在固定高度里互相重叠。2026-12-16 的指令面板、会话面板和 @ 文件引用面板都因此错乱。

修复：先调 `SelectionColor`，再调 `RowStyle`，让行样式最后写入。三处都在 `desktop/composer.go`。

用最小 `ui.NewTester` 布局用例验证：旧顺序下两个 Text 的 X 都是 0 且 Y 上下排列；改成先 `SelectionColor` 后，两段文字同一 Y 且 X 递增，说明横排和内边距恢复。
