# 根节点可选中会截获右键

2026-10-28 · explorer · high

相关文件：`desktop/page_explorer.go`

窗口根 Selectable() 会抢走全部右键，控件 RightClicked 永不触发；局部右键菜单的容器要 Unselectable()。
