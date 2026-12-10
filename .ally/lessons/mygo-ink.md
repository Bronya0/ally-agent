# 次级文字色不能用框架占位色

2026-10-29 · theme · medium

相关文件：`desktop/theme.go`

Theme.TextMuted 只给框架画占位；次要文字必须传 uikit.SecondaryInk，否则两者一起变淡。
