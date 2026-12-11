# 渲染不格式化整个 map

2026-11-03 · tools · medium

相关文件：`desktop/tool_details.go`

渲染期 fmt.Sprint(map) 先排序全部键再拼串，每帧一遍；先判类型取字段。
