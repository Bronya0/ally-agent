# 跳转前不能清构建区间

2026-11-13 · chat · medium

相关文件：`desktop/page_chat.go`

帧内先重置 st.built 再让搜索揭示/提示跳转读它，它们永远当行没建，跳转卡死。
