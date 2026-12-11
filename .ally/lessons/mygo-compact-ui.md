# 压缩改历史须同步列表和占用

2026-10-28 · chat · high

相关文件：`desktop/compact.go`

后端改写历史（压缩）时前端不跟着换消息列表：transcript 与底部占用跟真实历史分叉，还照旧落盘。
