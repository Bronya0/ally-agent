# 小体积大图也要按像素缩放

2026-10-28 · attachments · medium

相关文件：`desktop/attachments.go`

只按字节上限决定图片直传：PNG 截图几 kB 却有 3000px，模型白付 token；按像素边重编码，透明图先铺白。
