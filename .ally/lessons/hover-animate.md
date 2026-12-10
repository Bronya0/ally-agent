# 悬停动效别触发整窗重建

2026-11-03 · ui · medium

相关文件：`desktop/uikit/motion.go`

悬停淡入淡出别用 Animate：整帧重建并建无障碍树；改 HoverFade，减动效退回 Opacity。
