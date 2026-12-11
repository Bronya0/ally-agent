# Python stdin 源码显式声明 UTF-8

2026-11-01 · tools · medium

相关文件：`internal/app/biz_prompt.go`

原位置：`internal/app`

把含中文的 py 脚本经 stdin 喂 python3.9：按块解码，中文跨块即报 Non-UTF-8；首行补 coding cookie。
