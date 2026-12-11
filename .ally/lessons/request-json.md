# 避免同一请求反复编解码

2026-11-03 · protocol · medium

相关文件：`internal/app/prov_reasoning.go`

一次请求把同一份历史编三次：SDK 编码、传输层重写、工具 schema 哈希（可缓存）。
