# 按钮命中区和图标大小分开设

2026-11-05 · ui · medium

相关文件：`desktop/uikit/button.go`

原位置：`desktop/uikit`

IconButton 的 size 同时决定方块和图标(0.62)，补命中区必放大图标；用 IconButtonSized。
