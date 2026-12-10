# 删疑似死代码前先跨平台构建

2026-11-20 · build · high

相关文件：`scripts/build-all.sh`

原位置：`scripts`

平台文件共享的符号在 Windows 上误报；删前必跑 GOOS=darwin/linux CGO_ENABLED=0 go build。
