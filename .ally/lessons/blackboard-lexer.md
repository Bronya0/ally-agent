# 行内标记未闭合不能吞后续消息

2026-11-05 · agents · high

相关文件：`internal/blackboard/protocol.go`

行作用域状态(反引号/注释/伪标签)跨行续用会静默吞掉后续消息；无闭合标记即复位。
