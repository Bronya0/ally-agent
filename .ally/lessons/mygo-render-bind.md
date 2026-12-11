# 输入换行只在存盘时归一化

2026-10-31 · settings · medium

相关文件：`desktop/page_settings.go`

渲染期重写输入框绑定变量会抹掉当帧换行，像按键失灵；只在存盘归一。
