# ASR 端点按模型选，音频用 data URI

2026-11-03 · voice · medium

相关文件：`internal/app/biz_voice.go`

百炼 ASR 路由随模型而非模式：qwen3-asr→chat、qwen-audio/fun-asr→multimodal，音频只收 data URI。
