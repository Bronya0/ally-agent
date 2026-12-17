# 预置 fd

来自 [fd 10.5.2 官方 Release](https://github.com/sharkdp/fd/releases/tag/v10.5.2)。Windows 使用 MSVC，Linux 使用 musl，macOS 使用 Darwin。各平台包含 x64 和 ARM64。

`scripts/build.py` 与 ripgrep 共用离线解包流程，安装到可执行文件旁的 `tools/fd`（Windows 为 `tools/fd.exe`）。macOS 通用包合并两个架构，单架构包在签名前提取对应架构。

升级时替换六个归档，按官方 Release 校验 SHA-256，更新下表及 `third_party/fd/` 中的许可证。

| 归档 | SHA-256 |
| --- | --- |
| `fd-v10.5.2-aarch64-apple-darwin.tar.gz` | `81bf98a16d3d7230e4a9123fcede243d71ea31a577113476ed43f1cdf4773162` |
| `fd-v10.5.2-aarch64-pc-windows-msvc.zip` | `0ee570ad513e6e1909642dbd79bf7177cf3457652e912c27726582c0f49df86e` |
| `fd-v10.5.2-aarch64-unknown-linux-musl.tar.gz` | `63ea52cb31586e6d98efa2f06d73d542f16c7d0c4af0f07b579aaf9714cf907a` |
| `fd-v10.5.2-x86_64-apple-darwin.tar.gz` | `0f02e6000a8c896cd254cf4dccc7da1e604e77a32c6783609eed5e4cb07785e3` |
| `fd-v10.5.2-x86_64-pc-windows-msvc.zip` | `7edac75ef96b7e9a01ebb251a21ee86ea365a09adcfb865f1ec3346a906153b6` |
| `fd-v10.5.2-x86_64-unknown-linux-musl.tar.gz` | `7e2d07fa2b8807642aaec67b7e2972a9fbe4db26fcb340a7372392db42b26694` |
