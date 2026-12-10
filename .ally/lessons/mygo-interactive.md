# 拖动事件别抢窗口拖拽

2026-10-29 · ui · medium

相关文件：`desktop/header.go`

原位置：`desktop/uikit`

Dragged() 会让元素变 interactive，放在 DragWindow 区会抢走窗口拖拽，只在按钮上采集。
