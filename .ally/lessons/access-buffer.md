# 复用无障碍数组须避免切片别名

2026-11-03 · ui · medium

相关文件：`go.mod`

那行 make 在 mygo main 仍未修；复用缓冲区可归零，但 darwin 的 s.access=*tree 留着同一 slice，须双缓冲。
