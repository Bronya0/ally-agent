---
name: ally-md2other
description: 将 Markdown 排版为中文 Word 文档，可同时导出 PDF。
type: document-conversion
whenToUse: 交付 DOCX、PDF，或需要封面、目录、页码和标题编号时。
---

# Markdown 转 Word / PDF

从技能加载结果的 `dir` 取脚本目录。用 Ally `command` 在工作区运行，路径有空格时加引号。输入为 UTF-8，可带 BOM。先检查 `python -c "import docx"`，缺少依赖且获准安装时用同一解释器执行 `python -m pip install python-docx`。

```bash
python "<dir>/md2docx.py" "报告.md" -o "交付/报告.docx"
```

默认输出在源文件旁。已有同名文件会被替换，未获覆盖授权时另选文件名，同时检查同名 PDF。只按需求加参数。

- `--cover` 生成封面和目录。标题依次取首个一级标题、首个其他标题、源文件名。Word 中可右键更新目录域。
- `--header` 显示标题，`--footer` 添加页码。`--numbering` 为标题编号，检测到手写编号时跳过。
- `--pdf` 同时生成同名 PDF，需 Windows、WPS Office 和 `pywin32`。其他环境可先交付 DOCX，再按可用工具处理 PDF。

本地图片相对源文件解析，缺失或损坏时会出现占位文字。表格内的字面管道符写成 `\|`。脚注汇总在文末。复杂 HTML、公式和图表应另行核对。

检查退出码和本次生成的路径。PDF 导出失败时保留新 DOCX，已有 PDF 可能是旧版。检查内容可用 `python-docx` 重读段落、表格和图片，版式问题需查看渲染结果。
