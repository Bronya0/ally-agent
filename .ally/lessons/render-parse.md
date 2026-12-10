# 渲染不重析工具参数和结果

2026-11-01 · tools · high

相关文件：`desktop/tool_cards.go`

渲染期每帧重新解析工具参数/结果，被帧数放大成 GC 压力；派生值挂 ui.Local memo，读同一份 JSON。
