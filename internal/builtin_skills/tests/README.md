# 内置技能 Python 回归测试

测试代码不嵌入运行时技能目录。使用已安装 `python-docx` 的 Python 3.9+ 在仓库根目录执行：

```bash
PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s internal/builtin_skills/tests -p 'test_*.py' -v
```

PDF 单测使用模拟的 WPS 与 LibreOffice 后端，不要求安装 Office。实际验收另用可用的文档引擎 CLI 导出并核对全部页面。
