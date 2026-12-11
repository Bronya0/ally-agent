# 先确认真到底再恢复跟随

2026-11-07 · chat · medium

相关文件：`desktop/page_chat.go`

滚轮缓动首帧位置未变，按贴底恢复 Follow 会取消滚动；只在实际下移到底恢复。
