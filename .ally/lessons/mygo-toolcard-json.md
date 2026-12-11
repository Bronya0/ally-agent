# 展开卡每帧格式化大 JSON

2026-10-28 · tools · low

相关文件：`desktop/tool_cards.go`

展开的工具卡每帧 json.MarshalIndent 一遍结果（大结果约0.5ms/帧）；暂留，真卡再加缓存。
