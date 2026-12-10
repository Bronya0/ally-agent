# 只展开的目录才按需读盘

2026-11-13 · explorer · medium

相关文件：`desktop/page_explorer.go`

Outline 每帧问所有可见行的 children，在里读盘会预读未展开的目录；按 Open 集合驱动。
