# GUI 诊断写应用日志而非 stderr

2026-11-11 · logging · medium

相关文件：`internal/app/infra_log.go`

stdlib log.Printf 不进 error-*.log（GUI 无 stderr），排障易误判有记录；诊断走 logAppError。
