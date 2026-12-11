# 折叠按钮标签只画一次

2026-10-29 · ui · medium

相关文件：`desktop/widgets.go`

ButtonBase.Label 不画字、flat/cardFlat 画；同一文字再 ui.Text 一遍即“详情 详情 ⌄”，带箭头只用 disclosure()。
