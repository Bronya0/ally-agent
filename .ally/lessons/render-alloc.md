# 字段格式化一次，区分分配和存活堆

2026-10-30 · tools · medium

相关文件：`desktop/tool_resources.go`

字段名表收口静态表，字段值每帧只格式化一次；累计分配不等于存活堆。
