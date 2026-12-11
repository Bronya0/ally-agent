# 未知工具不能默认标成 MCP

2026-10-28 · tools · medium

相关文件：`desktop/tool_details.go`

toolActionVerb 未登记名字的兜底返回 "Called MCP"，read/grep 不折叠就全被叫成 MCP 调用。
