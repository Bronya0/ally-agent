# Draw 内请求动画仍重建整窗

2026-10-28 · ui · high

相关文件：`desktop/rail.go`

Draw 里再调 AnimationFrame 等于没改，装饰层仍每帧重建整窗。
