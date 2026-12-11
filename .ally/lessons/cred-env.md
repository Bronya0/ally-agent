# 交互 shell 凭据非交互进程不可见

2026-11-29 · build · medium

相关文件：`scripts/release.py`

原位置：`scripts`

凭据只在 ~/.zshrc 里给交互式 zsh，bash/launchd 进程读不到；排查先试 zsh -ic。
