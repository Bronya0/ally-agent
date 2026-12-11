# 字体只用系统自带与内置 Inter

## 触发
给 diff、编辑器、代码块选字体时，按本机装了什么来命名，例如 JetBrains Mono、Cascadia Mono。它们不是 Windows 核心字体：Cascadia 随 Windows Terminal 分发，JetBrains 是用户自己装的。

## 影响
换台机器就回退成别的字形，行宽和观感都不一致。用户明确要求只准用自带字体（内置 Inter 除外），此事已返工两次。

## 修复
字体列表只写各平台保证存在的字体：Windows 用 Consolas、Courier New，macOS 用 Menlo，Linux 用 DejaVu Sans Mono、Liberation Mono，再加内置 Inter 与 system-ui。不要再出现 `diffFontFamily` 这类带第三方字体的独立列表；diff 与代码块共用 `monoFontFamily`。
