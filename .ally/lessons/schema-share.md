# 请求改 schema 前须私有副本

2026-11-01 · schema · high

相关文件：`internal/app/prov_adapter_responses.go`

schemautil.Map 的返回值会被 responses 适配器写入 strict/description，禁止返回共享的冻结清单。
