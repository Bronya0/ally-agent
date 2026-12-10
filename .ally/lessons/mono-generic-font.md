# 中文正文避免泛型字体回退

2026-11-03 · theme · high

相关文件：`desktop/theme.go`

字体用泛型 "" 或 "monospace"：中文每段重做字体匹配，79KB md 首屏 720ms。统一用 appFontFamily。
