# 先持久化协作消息再确认

2026-11-05 · agents · high

相关文件：`internal/app/orch_blackboard.go`

收信只进请求副本就 Ack，下一步丢协作约束；历史与确认须一起提交。
