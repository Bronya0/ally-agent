# 纯重绘帧不建无障碍树

2026-11-03 · ui · medium

相关文件：`go.mod`

原位置：`mygo ui/access.go`

UIA 碰过一次窗口后 mygo 每帧新 make 约 160KB 节点数组，占当天分配 45%；只重绘的帧不建。
