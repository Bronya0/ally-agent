# 失焦暂停也不延长通知有效期

2026-10-30 · ui · medium

相关文件：`desktop/notification_deadlines.go`

Toast 失焦/悬停暂停；全局提示按实际时间截止，过期队列不重播。
