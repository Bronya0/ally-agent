# 访达启动的工具探测走统一入口

2026-11-13 · tools · medium

相关文件：`internal/app/orch_validation.go`

原位置：`orch_validation.go`

访达启动的 App 只有 launchd PATH；新增工具链探测须走 lookupValidationTool，否则永远静默跳过。
