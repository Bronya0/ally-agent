# 普通滚轮转横向须跟踪滚动

2026-10-29 · ui · medium

相关文件：`desktop/widgets.go`

ScrollHorizontal 只吃 Shift+滚轮，纯横向容器普通滚轮无效；TrackScroll 后把 DY 转成 X。
