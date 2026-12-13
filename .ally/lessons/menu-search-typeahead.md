# 菜单中的搜索框能粘贴却打不了字

MyGo v1.0.0-beta.12 的 MenuBase 弹层会把冒泡来的字母、数字当作菜单首字母跳转。搜索框点亮后按 B，焦点会转到 beta 供应商；Windows 还会丢弃已处理按键对应的字符。直接粘贴不经过这条路径。

在 `desktop/composer.go` 保留搜索框的布局位置，用 `ui.AttachTo` 挂原生输入框，隔开菜单的键盘事件。不要直接吞下按键，否则 Windows 仍不交付字符。

`TestModelMenuSearchRefreshesChangedMetadata` 先发按键再发文字，修复前 B 无法筛掉 alpha，修复后只保留 beta。只测 `Type` 无法复现。
