# 复用换页校验 token 并清旧正文

2026-11-07 · preview · medium

相关文件：`desktop/workspace_media.go`

换页须换 token，事件和异步命令都校验；Reset 清旧正文，否则误操作新文件。
