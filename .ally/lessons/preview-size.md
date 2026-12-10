# 低清缩略图预览须按原图解码

2026-11-12 · preview · medium

相关文件：`desktop/image_preview.go`

待发图只有 256px 芯片，预览拿缓存尺寸判断清晰度就永不补解码；按源解码，别放大。
