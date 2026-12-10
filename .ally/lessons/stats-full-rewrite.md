# 定时全量重写日统计会放大开销

2026-11-03 · stats · medium

相关文件：`internal/app/biz_stats.go`

统计每 5 秒把当天整份日文件重写一遍（marshal + 临时文件改名），记录越多越贵。
