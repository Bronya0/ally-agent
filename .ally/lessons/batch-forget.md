# 批删只移除后端确认成功的项

2026-11-18 · session · medium

相关文件：`desktop/rail.go`

批量删除后无条件 forget 全部 id，后端拒删的运行中会话被清出内存；只 forget 成功的。
