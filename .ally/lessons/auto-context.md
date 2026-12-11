# 请求入口约束自动上下文总量

2026-11-22 · context · medium

相关文件：`internal/app/biz_context_budget.go`

原位置：`internal/app`

单项限长不能约束合计；请求入口守总预算，超限拒发，不能静默丢规则或清单。
