# 拉取结果必须绑定下拉选项

2026-10-28 · models · medium

相关文件：`desktop/page_models.go`

取回的列表只写进 state 不给控件当选项，用户看到“拉取成功”却无处可选，以为下拉坏了。
