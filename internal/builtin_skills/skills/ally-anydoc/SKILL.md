---
name: ally-anydoc
description: 将 Word、Excel、PPT、OpenDocument、RTF、PDF、EPUB、CSV 转为 Markdown。
type: document-conversion
whenToUse: 需提取这些文档的内容，或 read 返回 E_DOCUMENT_UNSUPPORTED。
---

在工作区用 `command` 执行（Node.js 20+；首次 npx 可能下载，遵循安装授权）。已有 AnyDoc CLI 可直接用 `anydoc`；缺少 Node 时优先用现有本地工具。

```bash
npx -y @firecrawl/anydoc "docs/report.v2.pdf" -o "docs/.report.v2_ally_convert.md"
```

- 交付按用户指定路径；仅阅读生成源文件旁的 `.<文件名去掉末尾扩展名>_ally_convert.md`，不可写时用工作区 `.tmp/anydoc/`。未获覆盖授权则换新路径。
- 自动识别格式，必要时用 `--format csv` 等；参数查 `--help`。
- 退出 `0` 后用 `read` 按需分段读取新输出，核对表格、数字、公式；图片可能仅保留替代文本。`1` 转换失败、`2` 参数错误，查 stderr；失败不读取旧输出。
- 退出 `3`：PDF 有页面需 OCR。查看 stderr 页码，优先本机 OCR。仅经用户明确同意上传整份 PDF，才加 `--ocr hosted`；强制逐页 OCR 再加 `--parse-mode ocr`。不在命令或日志中写密钥。
