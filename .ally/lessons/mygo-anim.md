# Loop 每帧重建，改只重绘

2026-10-28 · ui · high

相关文件：`desktop/uikit/motion.go`

原位置：`desktop`

循环动画用 Element.Loop：每帧重建整个界面（60帧57次）。改 Draw+AnimationFrameRate。
