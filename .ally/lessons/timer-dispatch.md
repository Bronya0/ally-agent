# 已排队的计时回调也要验版本

2026-11-07 · memory · medium

相关文件：`desktop/memory_tidy.go`

Stop 撤不回已排队的 UI 回调；须验 generation，否则旧回调清掉新计时器并提前释放。
