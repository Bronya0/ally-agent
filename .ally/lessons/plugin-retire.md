# 卸载等待旧存储写回，校验版本

2026-11-07 · plugins · high

相关文件：`resources/plugin/pluginHost.mjs`

原位置：`desktop/pluginhost`

异步卸载须返回 Promise；旧存储写回与安装/删除共锁并验版本，否则覆盖新数据。
