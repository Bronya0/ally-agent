# 裁剪恢复卡片不能硬写成功

2026-11-07 · chat · medium

相关文件：`desktop/compact.go`

裁剪重建工具卡时硬写 success 会把失败或取消伪装成成功；复用状态判定并保留结果元数据。
