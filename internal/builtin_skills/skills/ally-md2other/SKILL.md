---
name: ally-md2other
description: 将 Markdown 排版为参照国标的中文 Word 报告，可同时导出 PDF。
type: document-conversion
whenToUse: 交付 DOCX、PDF，尤其需封面、目录、页码或多级标题编号时。
---

从技能加载结果的 `dir` 获取脚本目录，在工作区用 `command` 执行。输入 UTF-8（可带 BOM）。选用能 `import docx` 的 Python 3.9+（优先现有环境；获准安装时用同一解释器 `-m pip install python-docx`）。

```bash
python3 "<dir>/md2docx.py" "报告.md" -o "交付/报告.docx"
```

- 默认参考 GB/T 9704-2012 的 A4 版心、二号小标宋标题、三号仿宋正文和黑体/楷体/仿宋层级；技术报告保留紧凑表格、代码及可选封面，不是完整党政机关公文模板。
- 默认输出为源文件同名 DOCX；已有目标默认拒绝覆盖，仅获授权时加 `--overwrite`（包括 PDF）。
- `--cover` 封面和可更新目录（默认含标题链接，Word/WPS 可更新页码）；`--header` 页眉、`--footer` 页码、`--numbering` 多级标题编号（原文已有编号时跳过）。
- `--pdf` 同时导出：Windows 优先 WPS + pywin32；其他平台或 WPS 失败时使用已安装的 LibreOffice。正式排版需安装对应小标宋、仿宋、黑体、楷体；缺少字体时先配置可用字体，不把缺字 PDF 当作成功交付。
- 本地图片相对源文件解析；表格内字面管道符用 `\|`。脚注集中在文末；复杂 HTML、公式、图表及不支持的 Markdown 扩展另行处理。
- 检查退出码、本次输出路径和实际内容，PDF 失败仍保留新 DOCX，旧 PDF 不可当本次产物。正式交付核对渲染效果。
