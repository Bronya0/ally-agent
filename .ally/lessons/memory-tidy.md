# 内存回收只低频按需触发

2026-11-04 · memory · medium

相关文件：`desktop/memory_tidy.go`

别在每帧或定时器里调 FreeOSMemory：STW 加缺页抖动；只低频用户动作触发，1 分钟节流。
