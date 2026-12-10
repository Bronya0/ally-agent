# 悬停菜单只建当前浮层

2026-11-02 · models · medium

相关文件：`desktop/composer.go`

悬停浮层别改成点击折叠（用户要悬停）；一帧只建一个浮层+粘滞，行 hover 与池层 hover 分开判。
