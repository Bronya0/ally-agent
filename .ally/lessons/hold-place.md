# 折叠留位要量元素位置并暂停跟随

2026-11-13 · chat · medium

相关文件：`desktop/page_chat.go`

折叠保持位置要量元素真实 Y，滚动偏移变化不代表内容移动；st.Follow 须同步置 false。
