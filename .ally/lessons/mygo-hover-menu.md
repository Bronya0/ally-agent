# 菜单触发器失去悬停不能卸载

2026-10-30 · chat · medium

相关文件：`desktop/page_chat.go`

悬停才渲染的行里挂 popover：指针移到浮层行失焦、控件被删，菜单跟着消失点不到；改常驻+Opacity/Disabled。
