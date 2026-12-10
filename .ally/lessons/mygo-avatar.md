# 位图动画用绘制级调度

2026-10-28 · ui · medium

相关文件：`desktop/native_assets.go`

逐帧动画用 c.After 推进也是每秒十几次整窗重建；位图改 Draw+p.After。
