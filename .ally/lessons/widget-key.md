# 改键生成方式也要保持键值

2026-11-03 · ui · medium

相关文件：`desktop/widgets.go`

每行 key 用 Sprintf 每帧解析格式串；统一 widgetKey，输出须逐字节不变否则元素状态重置。
