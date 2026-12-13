---
name: ally-anydoc
description: 用 AnyDoc 提取办公文档、PDF、EPUB 和 CSV 的内容，转为 Markdown。
type: document-conversion
whenToUse: 需要阅读或转换这些文档，尤其是 read 返回 E_DOCUMENT_UNSUPPORTED 时。
---

# 提取文档内容

用 Ally `command` 在工作区运行。需 Node.js 20+，`npx` 首次执行可能联网下载，遵循用户的安装授权。缺少 Node 时可用已有的本地文档工具。

```bash
npx -y @firecrawl/anydoc "docs/report.v2.pdf" -o "docs/.report.v2_ally_convert.md"
```

- 交付时用用户指定的路径。仅供阅读时，在源文件旁生成 `.<去掉最后扩展名的文件名>_ally_convert.md`。目录不可写时改用工作区 `.tmp/anydoc/`。已有文件未获覆盖授权时换新路径。
- 默认自动识别格式。检测失败或从标准输入读取 CSV 时可指定 `--format csv` 等实际格式。参数不明查 `npx -y @firecrawl/anydoc --help`。
- 退出码 `0` 后用 `read` 分段读本次输出，核对关键表格、数字和公式。嵌入图片可能只保留替代文本。`1` 检查加密、文件损坏和格式支持，`2` 检查命令参数。

## 扫描 PDF

退出码 `3` 表示有页面需要 OCR。根据 stderr 说明涉及页码，勿把部分内容当作完整结果。优先使用本机 OCR。只有用户明确同意把整份 PDF 发给 Firecrawl 后，才在上面的命令中加入 `--ocr hosted`。需逐页 OCR 时再加 `--parse-mode ocr`。不要把密钥写入命令或日志。
