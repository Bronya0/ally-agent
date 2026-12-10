# 新会话首帧前初始化并列 map

2026-11-06 · chat · high

相关文件：`desktop/page_chat.go`

给会话加并列 map 只随 MD 初始化就写：新建会话已建 MD，nil map 写入首帧 panic 崩进程。
