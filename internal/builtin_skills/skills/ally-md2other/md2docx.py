"""Markdown → Word (.docx) 中文报告模板，可选 WPS/LibreOffice 导出 PDF。

python md2docx.py input.md -o output.docx --cover --header --footer --numbering --pdf
默认不覆盖已有文件；明确允许替换时使用 --overwrite。
"""

import argparse
import os
import re
import shutil
import signal
import subprocess
import sys
from contextlib import ExitStack
from dataclasses import dataclass, field
from datetime import date
from itertools import chain
from pathlib import Path
from tempfile import TemporaryDirectory
from typing import Optional
from urllib.parse import unquote
from zipfile import BadZipFile, ZipFile

from docx import Document
from docx.enum.table import WD_TABLE_ALIGNMENT
from docx.enum.text import WD_ALIGN_PARAGRAPH, WD_LINE_SPACING
from docx.oxml import OxmlElement
from docx.oxml.ns import qn
from docx.opc.constants import RELATIONSHIP_TYPE as RT
from docx.shared import Cm, Inches, Pt, RGBColor
from docx.text.paragraph import Paragraph

# ═══════════════════════════════════════════════════════════
#  样式常量 —— 参照 GB/T 9704-2012 的中文技术报告模板
# ═══════════════════════════════════════════════════════════

# 字体族
FONT_NAME_BODY_CN = "仿宋_GB2312"
FONT_NAME_TITLE_CN = "方正小标宋简体"
# 黑体字族在 macOS 的系统名称为 Heiti SC。其他平台使用公文约定的黑体。
FONT_NAME_SECTION_CN = "Heiti SC" if sys.platform == "darwin" else "黑体"
FONT_NAME_QUOTE_CN = "楷体_GB2312"
FONT_NAME_TABLE_CN = FONT_NAME_SECTION_CN
FONT_NAME_EN = "Times New Roman"
FONT_CODE = "Courier New"

# 字号
FONT_SIZE_BODY = Pt(16)       # 三号
FONT_SIZE_TABLE = Pt(12)      # 小四：技术表格按内容密度适当调整
FONT_SIZE_CODE = Pt(10.5)
FONT_SIZE_FOOTNOTE = Pt(10.5)
FONT_SIZE_CAPTION = Pt(10.5)
FONT_SIZE_PAGE = Pt(14)       # 四号

# 正文颜色
COLOR_BODY = RGBColor(0, 0, 0)                 # 纯黑
COLOR_HEADING_1 = "000000"
COLOR_HEADING_2 = "000000"
COLOR_HEADING_3 = "000000"
COLOR_HEADING_4 = "000000"
COLOR_LINK = "174A79"  # 技术报告保留可识别的链接色
COLOR_CODE_LANG = "666666"

# Markdown 顶级标题按报告标题处理，其余层级对应公文正文标题字族。
HEADING_CONFIG = {
    1: {"font": FONT_NAME_TITLE_CN, "size": Pt(22), "color": COLOR_HEADING_1,
        "space_before": Pt(18), "space_after": Pt(14)},
    2: {"font": FONT_NAME_SECTION_CN, "size": Pt(16), "color": COLOR_HEADING_2,
        "space_before": Pt(14), "space_after": Pt(6)},
    3: {"font": FONT_NAME_QUOTE_CN, "size": Pt(16), "color": COLOR_HEADING_3,
        "space_before": Pt(10), "space_after": Pt(6)},
    **{level: {"font": FONT_NAME_BODY_CN, "size": Pt(16), "color": COLOR_HEADING_4,
               "space_before": Pt(8), "space_after": Pt(4)} for level in range(4, 7)},
}

# 表格配色
TABLE_HEADER_BG = "EDEDED"
TABLE_ROW_EVEN = "F7F7F7"

# 引用块配色
BLOCKQUOTE_BG = "F6F6F6"
BLOCKQUOTE_BORDER = "888888"

# 代码块配色
CODE_BLOCK_BG = "F7F7F7"
CODE_BLOCK_BORDER = "D9D9D9"

# 图片最大宽度
MAX_IMAGE_WIDTH = Inches(6.2)

@dataclass
class _DocumentState:
    base_dir: Path = field(default_factory=Path.cwd)
    image_counter: int = 0
    table_counter: int = 0
    numbering_id: Optional[int] = None
    heading_anchors: dict = field(default_factory=dict)
    heading_bookmarks: list = field(default_factory=list)
    heading_index: int = 0


def _state(part):
    """转换状态归属文档，避免批量/并发转换串号。"""
    if not hasattr(part, "_md2other_state"):
        part._md2other_state = _DocumentState()
    return part._md2other_state

# 正文行距
BODY_LINE_SPACING_FIXED = Pt(28)
BODY_FIRST_LINE_INDENT = Pt(32)  # 三号正文左空 2 个汉字


# ═══════════════════════════════════════════════════════════
#  XML / OPC 辅助
# ═══════════════════════════════════════════════════════════


def set_cell_shading(cell, color_hex):
    tc_pr = cell._element.get_or_add_tcPr()
    shading = OxmlElement("w:shd")
    shading.set(qn("w:fill"), color_hex)
    shading.set(qn("w:val"), "clear")
    tc_pr.append(shading)


def set_paragraph_shading(paragraph, color_hex):
    p_pr = paragraph._element.get_or_add_pPr()
    shading = OxmlElement("w:shd")
    shading.set(qn("w:fill"), color_hex)
    shading.set(qn("w:val"), "clear")
    p_pr.append(shading)


def set_paragraph_left_border(paragraph, color_hex, width_pt=3):
    """给段落加左边框（用于 blockquote）"""
    p_pr = paragraph._element.get_or_add_pPr()
    borders = OxmlElement("w:pBdr")
    left = OxmlElement("w:left")
    left.set(qn("w:val"), "single")
    left.set(qn("w:sz"), str(width_pt * 8))
    left.set(qn("w:space"), "4")
    left.set(qn("w:color"), color_hex)
    borders.append(left)
    p_pr.append(borders)


def add_horizontal_line(doc, color="999999", size=6):
    """添加水平分隔线"""
    p = doc.add_paragraph()
    _bottom_rule(p, color, size)
    return p


def _bottom_rule(p, color, size, space=1):
    p_pr = p._element.get_or_add_pPr()
    borders = OxmlElement("w:pBdr")
    bottom = OxmlElement("w:bottom")
    bottom.set(qn("w:val"), "single")
    bottom.set(qn("w:sz"), str(size))
    bottom.set(qn("w:space"), str(space))
    bottom.set(qn("w:color"), color)
    borders.append(bottom)
    p_pr.append(borders)


# ═══════════════════════════════════════════════════════════
#  页脚 — 页码
# ═══════════════════════════════════════════════════════════


def _add_page_number(section):
    """参照四号数字及一字线，保留技术报告居中页码。"""
    footer = section.footer
    footer.is_linked_to_previous = False
    p = footer.paragraphs[0] if footer.paragraphs else footer.add_paragraph()
    p.alignment = WD_ALIGN_PARAGRAPH.CENTER
    p.paragraph_format.space_before = Pt(0)
    p.paragraph_format.space_after = Pt(0)
    p.add_run("— ")
    _field_char(p, "begin")
    _field_instruction(p, " PAGE ")
    _field_char(p, "separate")
    p.add_run("")
    _field_char(p, "end")
    p.add_run(" —")
    for run in p.runs:
        _set_run_font_cn(run, "宋体", size=FONT_SIZE_PAGE, color=COLOR_BODY)


def _add_header(section, title):
    """给 section 添加页眉（封面页不显示）"""
    header = section.header
    header.is_linked_to_previous = False
    p = header.paragraphs[0] if header.paragraphs else header.add_paragraph()
    p.alignment = WD_ALIGN_PARAGRAPH.LEFT
    p.paragraph_format.space_before = Pt(0)
    p.paragraph_format.space_after = Pt(0)
    run = p.add_run(title)
    _set_run_font_cn(run, FONT_NAME_TABLE_CN, size=FONT_SIZE_CAPTION, color="333333")
    _bottom_rule(p, "BFBFBF", 4, 5)


# ═══════════════════════════════════════════════════════════
#  字体 / Run 辅助（细粒度函数族）
# ═══════════════════════════════════════════════════════════


def _set_run_font_simple(run, size=None, color=None, font_name=None, bold=False, italic=False):
    """基础的字体设置，不触及 eastAsia"""
    if font_name:
        run.font.name = font_name
    if size:
        run.font.size = size
    if bold:
        run.bold = True
    if italic:
        run.italic = True
    if color:
        run.font.color.rgb = RGBColor.from_string(color) if isinstance(color, str) else color


def _set_run_font_cn(run, cn_font, en_font=None, bold=False, italic=False,
                     strike=False, size=None, color=None):
    """同时设置中西文字体"""
    en_font = en_font or FONT_NAME_EN
    r_pr = run._element.get_or_add_rPr()
    r_fonts = r_pr.find(qn("w:rFonts"))
    if r_fonts is None:
        r_fonts = OxmlElement("w:rFonts")
        r_pr.insert(0, r_fonts)
    r_fonts.set(qn("w:eastAsia"), cn_font)
    r_fonts.set(qn("w:ascii"), en_font)
    r_fonts.set(qn("w:hAnsi"), en_font)
    if size:
        run.font.size = size
    if bold:
        run.bold = True
    if italic:
        run.italic = True
    if strike:
        run.font.strike = True
    if color:
        run.font.color.rgb = RGBColor.from_string(color) if isinstance(color, str) else color


def set_body_font(run, bold=False, italic=False, strike=False, size=None, **kwargs):
    """正文：三号仿宋。"""
    _set_run_font_cn(run, FONT_NAME_BODY_CN, bold=bold, italic=italic, strike=strike,
                     size=size or FONT_SIZE_BODY, color=COLOR_BODY)


def set_heading_font(run, level, size=None, italic=False, strike=False, **kwargs):
    """标题按层级设置字号和颜色。"""
    cfg = HEADING_CONFIG.get(level, HEADING_CONFIG[4])
    _set_run_font_cn(run, cfg["font"], bold=True, italic=italic, strike=strike,
                     size=size or cfg["size"], color=cfg["color"])


def set_table_header_font(run, size=None, italic=False, strike=False, **kwargs):
    """表头：黑体。"""
    _set_run_font_cn(run, FONT_NAME_TABLE_CN, bold=True, italic=italic, strike=strike,
                     size=size or FONT_SIZE_TABLE, color=COLOR_HEADING_1)


def set_table_cell_font(run, size=None, bold=False, italic=False, strike=False, **kwargs):
    """表体：仿宋。"""
    _set_run_font_cn(run, FONT_NAME_BODY_CN, bold=bold, italic=italic, strike=strike,
                     size=size or FONT_SIZE_TABLE,
                     color=COLOR_BODY)


def set_quote_font(run, size=None, bold=False, italic=False, strike=False, **kwargs):
    """引用：楷体"""
    _set_run_font_cn(run, FONT_NAME_QUOTE_CN, bold=bold, italic=italic, strike=strike,
                     size=size or FONT_SIZE_BODY, color=COLOR_BODY)


def set_code_font(run, size=None, **kwargs):
    """代码：可移植等宽字体。"""
    _set_run_font_simple(run, font_name=FONT_CODE,
                         size=size or FONT_SIZE_CODE)


def set_code_inline_font(run, size=None):
    """行内代码：等宽字体及强调色。"""
    _set_run_font_simple(run, font_name=FONT_CODE,
                         size=size or FONT_SIZE_BODY, color="333333")


def set_link_font(run, size=None):
    """链接：无下划线，蓝色 0563C1"""
    _set_run_font_cn(run, FONT_NAME_BODY_CN, size=size or FONT_SIZE_BODY,
                     color=COLOR_LINK)
    run.underline = False


# ═══════════════════════════════════════════════════════════
#  内联标记解析
# ═══════════════════════════════════════════════════════════


# 编译一次，代码 span 和转义符优先，避免把代码内容再次当作格式。
_INLINE_PATTERN = re.compile(
    r"(?P<escape>\\[\\`*{}\[\]()#+\-.!_>~|])"
    r"|(?P<code>(?P<ticks>`+)(?!`)(?:(?!(?P=ticks)(?!`)).)+?(?P=ticks)(?!`))"
    r"|(?P<image>!\[[^\]]*\]\((?:[^()\\]|\\.|\([^()]*\))*\))"
    r"|(?P<link>\[[^\]]*\]\((?:[^()\\]|\\.|\([^()]*\))*\))"
    r"|(?P<auto><(?:https?|mailto):[^>\s]+>)"
    r"|(?P<br><br\s*/?>)"
    r"|(?P<strong_em>\*\*\*(?!\*).+?\*\*\*(?!\*))"
    r"|(?P<strong>\*\*(?!\*).+?\*\*(?!\*))"
    r"|(?P<strong2>__(?!_)(?=\S).+?(?<!\s)__(?!_))"
    r"|(?P<em>(?<!\*)\*(?!\*).+?(?:(?<!\*)|(?<=\*\*))\*(?!\*))"
    r"|(?P<em2>(?<![\w])_(?!_)(?=\S).+?(?<!\s)(?:(?<!_)|(?<=__))_(?![\w]))"
    r"|(?P<strike>~~.+?~~)"
    r"|(?P<footnote>\[\^[\w-]+\])",
    re.IGNORECASE,
)


# 列对齐：分隔行里的冒号决定每一列的对齐方式。
def _column_alignments(delimiters):
    aligns = []
    for cell in delimiters:
        left, right = cell.startswith(':'), cell.endswith(':')
        if left and right:
            aligns.append(WD_ALIGN_PARAGRAPH.CENTER)
        elif right:
            aligns.append(WD_ALIGN_PARAGRAPH.RIGHT)
        elif left:
            aligns.append(WD_ALIGN_PARAGRAPH.LEFT)
        else:
            aligns.append(None)
    return aligns


def _plain_heading_text(text, depth=0):
    """取标题中的可见文本，用于封面、页眉、编号检测和书签名。"""
    if depth >= 32:
        return text
    chunks = []
    pos = 0
    for match in _INLINE_PATTERN.finditer(text):
        chunks.append(text[pos:match.start()])
        token, kind = match.group(0), match.lastgroup
        if kind == 'escape':
            value = token[1:]
        elif kind == 'code':
            ticks = len(match.group('ticks'))
            value = token[ticks:-ticks].replace('\n', ' ')
            if value.startswith(' ') and value.endswith(' ') and value.strip():
                value = value[1:-1]
        elif kind in ('link', 'image'):
            label, target = token[2 if kind == 'image' else 1:].split('](', 1)
            value = _plain_heading_text(label, depth + 1) if label else _link_destination(target[:-1])
        elif kind == 'auto':
            value = token[1:-1]
            if value.lower().startswith('mailto:'):
                value = value[7:]
        elif kind == 'br':
            value = ' '
        elif kind == 'footnote':
            value = ''
        else:
            trim = {'strong_em': 3, 'strong': 2, 'strong2': 2, 'em': 1,
                    'em2': 1, 'strike': 2}.get(kind)
            value = _plain_heading_text(token[trim:-trim], depth + 1) if trim else token
        chunks.append(value)
        pos = match.end()
    chunks.append(text[pos:])
    return ''.join(chunks)


def _heading_slug(text):
    # 常用 Markdown 锚点形式：小写，空格转连字符，去掉标点。
    return re.sub(r'\s+', '-', re.sub(r'[^\w\s-]', '', text.lower()).strip())


def _heading_blocks(blocks):
    for block in blocks:
        if block[0] == 'heading':
            yield block
        elif block[0] == 'list_content':
            yield from _heading_blocks(block[2])


def _register_heading_bookmarks(doc, blocks):
    """先建立标题锚点映射，前向引用也能定位；书签使用 Word 兼容的 ASCII 名。"""
    state = _state(doc.part)
    for block in _heading_blocks(blocks):
        slug = _heading_slug(_plain_heading_text(block[2]))
        unique = slug
        suffix = 1
        while unique in state.heading_anchors:
            unique = f'{slug}-{suffix}'
            suffix += 1
        number = len(state.heading_bookmarks) + 1
        name = f'md_heading_{number}'
        state.heading_anchors[unique] = name
        state.heading_bookmarks.append(name)


def _append_hyperlink(paragraph, target, build_runs):
    """把 build_runs 产生的 run 包进一个可点击的超链接。"""
    hyperlink = OxmlElement('w:hyperlink')
    if target.startswith('#'):
        fragment = unquote(target[1:]).lower()
        anchors = _state(paragraph.part).heading_anchors
        anchor = anchors.get(fragment) or anchors.get(_heading_slug(fragment))
        if anchor is None:
            print(f"警告: 未找到内部链接目标 {target}", file=sys.stderr)
            build_runs()
            return
        hyperlink.set(qn('w:anchor'), anchor)
    else:
        rel_id = paragraph.part.relate_to(target, RT.HYPERLINK, is_external=True)
        hyperlink.set(qn('r:id'), rel_id)
    first_run = len(paragraph.runs)
    build_runs()
    for run in paragraph.runs[first_run:]:
        run.font.color.rgb = RGBColor.from_string(COLOR_LINK)
        run.underline = False
        hyperlink.append(run._element)
    paragraph._p.append(hyperlink)


def _link_destination(text):
    """去掉可选的 Markdown 标题和包围路径的尖括号。"""
    text = text.strip()
    if text.startswith('<') and '>' in text:
        text = text[1:text.index('>')]
    else:
        text = re.sub(r'''\s+["'].*["']$''', '', text)
    return re.sub(r"\\([\\() ])", r"\1", text)


def add_inline_runs(paragraph, text, base_size=None, base_bold=False,
                    base_italic=False, footnotes=None, context="body",
                    heading_level=4, base_strike=False, _depth=0):
    """解析内联标记，保留所在段落的字体及嵌套格式。"""
    base_size = base_size or FONT_SIZE_BODY
    footnotes = footnotes or {}
    default_font = {
        "body": set_body_font,
        "table": set_table_cell_font,
        "table_header": set_table_header_font,
        "quote": set_quote_font,
        "heading": lambda r, **kw: set_heading_font(r, heading_level, **kw),
    }.get(context, set_body_font)

    def plain(value):
        run = paragraph.add_run(value)
        default_font(run, bold=base_bold, italic=base_italic,
                     strike=base_strike, size=base_size)
        return run

    # 不让人为构造的深度嵌套耗尽 Python 调用栈。
    if _depth >= 32:
        plain(text)
        return

    pos = 0
    for match in _INLINE_PATTERN.finditer(text):
        if match.start() > pos:
            plain(text[pos:match.start()])
        token = match.group(0)
        kind = match.lastgroup
        if kind == "escape":
            plain(token[1:])
        elif kind == "image":
            alt, target = token[2:].split('](', 1)
            _try_insert_image(paragraph, _link_destination(target[:-1]), alt)
        elif kind == "br":
            plain("").add_break()
        elif kind == "auto":
            target = token[1:-1]
            label = target[len('mailto:'):] if target.lower().startswith('mailto:') else target
            _append_hyperlink(paragraph, target, lambda: plain(label))
        elif kind == "link":
            label, target = token[1:].split('](', 1)
            target = _link_destination(target[:-1])
            # 空标签（[](...)）在 Word 里会是一个不可见链接，改用目标地址当显示文本。
            _append_hyperlink(paragraph, target, lambda: add_inline_runs(
                paragraph, label or target, base_size, base_bold, base_italic,
                footnotes, context, heading_level, base_strike, _depth + 1))
        elif kind == "footnote":
            name = token[2:-1]
            if name not in footnotes:
                # 没有定义的脚注按字面文本输出，避免出现指向空处的上标编号。
                plain(token)
            else:
                run = plain(f"[{name}]")
                run.font.size = FONT_SIZE_FOOTNOTE
                run.font.superscript = True
        elif kind == "code":
            ticks = len(match.group('ticks'))
            inner = token[ticks:-ticks].replace('\n', ' ')
            if inner.startswith(' ') and inner.endswith(' ') and inner.strip():
                inner = inner[1:-1]
            run = plain(inner)
            set_code_inline_font(run, size=base_size)
        else:
            trim = {"strong_em": 3, "strong": 2, "strong2": 2,
                    "em": 1, "em2": 1, "strike": 2}[kind]
            add_inline_runs(
                paragraph, token[trim:-trim], base_size,
                base_bold or kind in ("strong", "strong2", "strong_em"),
                base_italic or kind in ("em", "em2", "strong_em"),
                footnotes, context, heading_level,
                base_strike or kind == "strike", _depth + 1,
            )
        pos = match.end()
    if pos < len(text):
        plain(text[pos:])


def _try_insert_image(paragraph, src, alt):
    """相对 Markdown 所在目录寻找本地图片，成功后才计数并生成图注。"""
    state = _state(paragraph.part)
    src_path = Path(unquote(src))
    if not src_path.is_absolute():
        src_path = state.base_dir / src_path
    run = None
    if src_path.is_file():
        try:
            run = paragraph.add_run()
            shape = run.add_picture(str(src_path))
            if shape.width <= 0 or shape.height <= 0:
                raise ValueError("图片尺寸无效")
        except Exception as exc:
            # python-docx 的损坏/不支持图片错误不都继承 ValueError。
            if run is not None:
                paragraph._p.remove(run._element)
            print(f"警告: 无法读取图片 {src}: {exc}", file=sys.stderr)
        else:
            section = paragraph.part.document.sections[-1]
            width = min(MAX_IMAGE_WIDTH, section.page_width - section.left_margin - section.right_margin)
            cell_width = getattr(paragraph._parent, 'width', None)
            if cell_width:
                # 普通列留 0.4cm 边距；极窄列也至少保留一半宽度，避免负数。
                width = min(width, max(cell_width // 2, cell_width - Cm(0.4)))
            height = section.page_height - section.top_margin - section.bottom_margin - Cm(1)
            scale = min(1, max(1, width) / shape.width, max(1, height) / shape.height)
            shape.width = max(1, int(shape.width * scale))
            shape.height = max(1, int(shape.height * scale))
            # 固定行高会把图片裁掉；取消正文首行缩进。
            paragraph.paragraph_format.line_spacing = 1.0
            paragraph.paragraph_format.first_line_indent = 0
            paragraph.alignment = WD_ALIGN_PARAGRAPH.CENTER
            state.image_counter += 1
            caption_xml = OxmlElement('w:p')
            previous = getattr(paragraph, '_last_image_caption', paragraph._p)
            previous.addnext(caption_xml)
            paragraph._last_image_caption = caption_xml
            caption_p = Paragraph(caption_xml, paragraph._parent)
            caption_p.alignment = WD_ALIGN_PARAGRAPH.CENTER
            cap_run = caption_p.add_run(f"图{state.image_counter} {alt}")
            _set_run_font_simple(cap_run, size=FONT_SIZE_CAPTION, color="444444",
                                 font_name=FONT_NAME_BODY_CN)
            return
    run = paragraph.add_run(f"[图片: {alt or src}]")
    set_body_font(run, italic=True, size=FONT_SIZE_BODY)
    run.font.color.rgb = RGBColor(0x99, 0x99, 0x99)


# ═══════════════════════════════════════════════════════════
#  自动封面
# ═══════════════════════════════════════════════════════════


def add_cover_page(doc, title):
    """技术报告封面，使用二号小标宋居中标题。"""
    p_title = doc.add_paragraph()
    p_title.alignment = WD_ALIGN_PARAGRAPH.CENTER
    p_title.paragraph_format.space_before = Pt(165)
    p_title.paragraph_format.space_after = Pt(24)
    p_title.paragraph_format.keep_with_next = True
    _set_run_font_cn(p_title.add_run(title), FONT_NAME_TITLE_CN,
                     size=Pt(22), color=COLOR_HEADING_1)

    today = date.today()
    p_date = doc.add_paragraph()
    p_date.alignment = WD_ALIGN_PARAGRAPH.CENTER
    _set_run_font_cn(p_date.add_run(f"{today.year}年{today.month}月{today.day}日"),
                     FONT_NAME_BODY_CN, size=FONT_SIZE_BODY, color=COLOR_BODY)
    doc.add_page_break()


# ═══════════════════════════════════════════════════════════
#  自动目录
# ═══════════════════════════════════════════════════════════


def _field_char(paragraph, kind):
    field = OxmlElement("w:fldChar")
    field.set(qn("w:fldCharType"), kind)
    paragraph.add_run()._element.append(field)


def _field_instruction(paragraph, text):
    instr = OxmlElement("w:instrText")
    instr.set(qn("xml:space"), "preserve")
    instr.text = text
    paragraph.add_run()._element.append(instr)


def add_toc(doc, blocks):
    """原生可更新 TOC 域，内置标题链接缓存，避免未更新时仅显示占位符。"""
    settings = doc.settings.element
    update = settings.find(qn('w:updateFields'))
    if update is None:
        update = OxmlElement('w:updateFields')
        settings.insert_element_before(update, 'w:hdrShapeDefaults', 'w:footnotePr',
                                       'w:endnotePr', 'w:compat')
    update.set(qn('w:val'), 'true')
    p_heading = doc.add_paragraph()
    _set_run_font_cn(p_heading.add_run("目  录"), FONT_NAME_SECTION_CN, bold=True,
                     size=Pt(16), color=COLOR_HEADING_1)
    p_heading.alignment = WD_ALIGN_PARAGRAPH.CENTER
    p_heading.paragraph_format.space_after = Pt(18)
    p_heading.paragraph_format.keep_with_next = True

    p = doc.add_paragraph()
    _field_char(p, "begin")
    _field_instruction(p, r'TOC \o "1-3" \h \z \u')
    _field_char(p, "separate")
    # 缓存不伪造页码。真实分页由 Word/WPS 更新原生域，或在 PDF 后端更新目录。
    headings = list(_heading_blocks(blocks))
    entries = [(block[1], _plain_heading_text(block[2]), bookmark)
               for block, bookmark in zip(headings, _state(doc.part).heading_bookmarks)
               if block[1] <= 3 and block[2]]
    for index, (level, title, bookmark) in enumerate(entries):
        if index:
            p = doc.add_paragraph()
        fmt = p.paragraph_format
        fmt.left_indent = Cm(0.55 * (level - 1))
        fmt.space_after = Pt(7)
        fmt.keep_together = True
        run = p.add_run(title)
        _set_run_font_cn(run, FONT_NAME_SECTION_CN if level == 1 else FONT_NAME_BODY_CN,
                         bold=level == 1, size=Pt(12), color=COLOR_HEADING_1)
        link = OxmlElement('w:hyperlink')
        link.set(qn('w:anchor'), bookmark)
        link.append(run._element)
        p._p.append(link)
    if not entries:
        _set_run_font_cn(p.add_run("暂无章节"), FONT_NAME_BODY_CN, size=Pt(11), color="666666")
    _field_char(p, "end")
    doc.add_page_break()


# ═══════════════════════════════════════════════════════════
#  元素构建
# ═══════════════════════════════════════════════════════════

_STRONG_NUMBERING = re.compile(
    r'^(?:\d+(?:\.\d+)+(?:[.、．)]|\s|$)'
    r'|\d+[、．)]|\d+\.(?!\d)'
    r'|[一二三四五六七八九十百千]+[、．]'
    r'|[（(][一二三四五六七八九十百千\d]+[）)]'
    r'|第[一二三四五六七八九十百千\d]+[章节篇]'
    r'|[A-Z]\)|(?:Part|Chapter)\s+\d+\b)', re.IGNORECASE
)
# “12 个要点”这类正文数字也可能像编号，单处不算数，多处出现才认为全文已手工编号。
_WEAK_NUMBERING = re.compile(r'^\d{1,3}\s+\S')
# 年份/月日是标题内容，不是章节编号（2026.12 发布、2026.12.22 更新）。
_DATE_HEADING = re.compile(r'^(?:19|20)\d{2}\.(?:0?[1-9]|1[0-2])(?:\.(?:0?[1-9]|[12]\d|3[01]))?(?:\s|$|[^.\d])')


def _detect_existing_numbering(blocks):
    """判断原文是否已手工编号：带标点的编号强匹配，纯数字加空格需出现两次以上。"""
    headings = [_plain_heading_text(block[2]) for block in blocks if block[0] == 'heading']
    if any(_STRONG_NUMBERING.match(title) and not _DATE_HEADING.match(title) for title in headings):
        return True
    return sum(1 for title in headings if _WEAK_NUMBERING.match(title)) >= 2


def _setup_heading_numbering(doc):
    """创建标题多级编号定义（1 / 1.1 / 1.1.1 ...）"""
    numbering = doc.part.numbering_part.element
    abstract_id = max((int(el.get(qn('w:abstractNumId')))
                       for el in numbering.findall(qn('w:abstractNum'))), default=-1) + 1
    num_id = max((int(el.get(qn('w:numId')))
                  for el in numbering.findall(qn('w:num'))), default=0) + 1

    # Abstract numbering
    abs_num = OxmlElement('w:abstractNum')
    abs_num.set(qn('w:abstractNumId'), str(abstract_id))

    # 对应 Markdown 的六级标题。
    for level in range(6):
        lvl = OxmlElement('w:lvl')
        lvl.set(qn('w:ilvl'), str(level))

        start = OxmlElement('w:start')
        start.set(qn('w:val'), '1')
        lvl.append(start)

        numFmt = OxmlElement('w:numFmt')
        numFmt.set(qn('w:val'), 'decimal')
        lvl.append(numFmt)

        pStyle = OxmlElement('w:pStyle')
        pStyle.set(qn('w:val'), doc.styles[f'Heading {level + 1}'].style_id)
        lvl.append(pStyle)

        lvlText = OxmlElement('w:lvlText')
        lvlText.set(qn('w:val'), '%1、' if level == 0 else '.'.join(f'%{i + 1}' for i in range(level + 1)))
        lvl.append(lvlText)

        lvlJc = OxmlElement('w:lvlJc')
        lvlJc.set(qn('w:val'), 'left')
        lvl.append(lvlJc)

        # 编号字体 + 颜色（与对应标题一致）
        rPr = OxmlElement('w:rPr')
        cfg = HEADING_CONFIG.get(level + 1, HEADING_CONFIG[4])
        rFonts = OxmlElement('w:rFonts')
        rFonts.set(qn('w:eastAsia'), HEADING_CONFIG[level + 1]['font'])
        rFonts.set(qn('w:ascii'), FONT_NAME_EN)
        rFonts.set(qn('w:hAnsi'), FONT_NAME_EN)
        rPr.append(rFonts)

        color = OxmlElement('w:color')
        color.set(qn('w:val'), cfg['color'])
        rPr.append(color)

        sz = OxmlElement('w:sz')
        sz.set(qn('w:val'), str(int(cfg['size'].pt * 2)))
        rPr.append(sz)

        szCs = OxmlElement('w:szCs')
        szCs.set(qn('w:val'), str(int(cfg['size'].pt * 2)))
        rPr.append(szCs)

        lvl.append(rPr)
        abs_num.append(lvl)

    # OOXML 要求 abstractNum 排在所有 num 实例之前。
    first_num = numbering.find(qn('w:num'))
    if first_num is None:
        numbering.append(abs_num)
    else:
        first_num.addprevious(abs_num)

    # Numbering instance
    num = OxmlElement('w:num')
    num.set(qn('w:numId'), str(num_id))
    abstractNumId = OxmlElement('w:abstractNumId')
    abstractNumId.set(qn('w:val'), str(abstract_id))
    num.append(abstractNumId)
    numbering.append(num)
    _state(doc.part).numbering_id = num_id


def _add_numpr_to_heading(paragraph, level):
    """给标题段落添加编号引用；numPr 必须排在 pPr 的 spacing/jc 之前。"""
    pPr = paragraph._element.get_or_add_pPr()
    numPr = pPr.get_or_add_numPr()
    numPr.get_or_add_ilvl().val = level - 1
    numPr.get_or_add_numId().val = _state(paragraph.part).numbering_id


def add_heading(doc, text, level, footnotes=None):
    cfg = HEADING_CONFIG.get(level, HEADING_CONFIG[4])
    h = doc.add_heading(level=level)
    # 清除默认 run
    for r in h.runs:
        r.text = ""
    h.paragraph_format.space_before = cfg["space_before"]
    h.paragraph_format.space_after = cfg["space_after"]
    # 一级标题居中
    if level == 1:
        h.alignment = WD_ALIGN_PARAGRAPH.CENTER
    # 仅当未检测到手动编号时才添加自动编号
    if _state(doc.part).numbering_id is not None:
        _add_numpr_to_heading(h, level)
    state = _state(doc.part)
    if state.heading_index < len(state.heading_bookmarks):
        bookmark_id = state.heading_index + 1
        name = state.heading_bookmarks[state.heading_index]
        state.heading_index += 1
        start = OxmlElement('w:bookmarkStart')
        start.set(qn('w:id'), str(bookmark_id))
        start.set(qn('w:name'), name)
        h._p.append(start)
    else:
        bookmark_id = None
    add_inline_runs(h, text, base_size=cfg["size"], base_bold=True,
                    footnotes=footnotes, context="heading", heading_level=level)
    if bookmark_id is not None:
        end = OxmlElement('w:bookmarkEnd')
        end.set(qn('w:id'), str(bookmark_id))
        h._p.append(end)


def add_body_paragraph(doc, text, footnotes=None):
    p = doc.add_paragraph()
    p.paragraph_format.line_spacing_rule = WD_LINE_SPACING.EXACTLY
    p.paragraph_format.line_spacing = BODY_LINE_SPACING_FIXED
    p.paragraph_format.first_line_indent = BODY_FIRST_LINE_INDENT  # 首行缩进2字符
    p.paragraph_format.space_after = Pt(3)
    p.alignment = WD_ALIGN_PARAGRAPH.JUSTIFY  # 两端对齐
    add_inline_runs(p, text, footnotes=footnotes, context="body")
    return p


def _content_width(text):
    """估算文本宽度，长文本应换行，最多计入 48 个宽度单位。"""
    w = 0
    for ch in text:
        w += 2 if '\u4e00' <= ch <= '\u9fff' or '\u3000' <= ch <= '\u303f' else 1
        if w >= 48:
            return 48
    return w


def _column_widths(headers, rows, available):
    """按内容比例分配列宽"""
    col_count = len(headers)
    # 计算每列最大宽度
    col_widths = [_content_width(h) for h in headers]
    for row in rows:
        for i in range(min(len(row), col_count)):
            col_widths[i] = max(col_widths[i], _content_width(row[i]))
    # 保留列宽下限。列太多无法满足 1.5cm 时，平均缩小下限；其余空间按内容权重分配。
    col_widths = [max(w + 2, 6) for w in col_widths]
    minimum = min(int(Cm(1.5)), int(available) // col_count)
    remaining = int(available) - minimum * col_count
    total = sum(col_widths)
    widths = [minimum + remaining * w // total for w in col_widths]
    # 整数舍入不应导致宽度总和缩水。
    widths[-1] += int(available) - sum(widths)
    return widths


def add_table(doc, headers, rows, aligns=None, footnotes=None):
    col_count = len(headers)
    if not col_count:
        raise ValueError("表格至少需要一列")
    aligns = aligns or [None] * col_count
    table = doc.add_table(rows=1 + len(rows), cols=col_count)
    table.alignment = WD_TABLE_ALIGNMENT.CENTER
    borders = OxmlElement("w:tblBorders")
    for edge in ("top", "bottom", "insideH", "insideV"):
        rule = OxmlElement(f"w:{edge}")
        rule.set(qn("w:val"), "single")
        rule.set(qn("w:sz"), "4")
        rule.set(qn("w:color"), "C8C8C8")
        borders.append(rule)
    table._tbl.tblPr.insert_element_before(borders, "w:tblLook")
    table.autofit = False

    # 智能列宽：按内容长度分配
    section = doc.sections[-1]
    widths = _column_widths(headers, rows,
                            section.page_width - section.left_margin - section.right_margin)
    for column, width in zip(table.columns, widths):
        column.width = width

    # 新建单元格已含空段落。一次遍历同时设置列宽与内容，保留首格文字作表注。
    for index, (table_row, values) in enumerate(zip(table.rows, chain([headers], rows))):
        header = index == 0
        tr_pr = table_row._tr.get_or_add_trPr()
        tr_pr.append(OxmlElement("w:cantSplit"))
        if header:
            tr_pr.append(OxmlElement("w:tblHeader"))
        for col, cell in enumerate(table_row.cells):
            cell.width = widths[col]
            if index % 2 == 0:
                set_cell_shading(cell, TABLE_HEADER_BG if header else TABLE_ROW_EVEN)
            paragraph = cell.paragraphs[0]
            if col < len(values) and values[col]:
                add_inline_runs(paragraph, values[col], base_size=FONT_SIZE_TABLE,
                                base_bold=header, footnotes=footnotes,
                                context="table_header" if header else "table")
            align = aligns[col] if col < len(aligns) else None
            if align is not None:
                paragraph.alignment = align
            elif header:
                paragraph.alignment = WD_ALIGN_PARAGRAPH.CENTER
            fmt = paragraph.paragraph_format
            fmt.space_before = fmt.space_after = Pt(5)
            if header:
                fmt.keep_with_next = True

    # 只生成表号；不把“编号”等第一列表头误当成表名。
    state = _state(doc.part)
    state.table_counter += 1
    cap_p = doc.add_paragraph()
    cap_p.alignment = WD_ALIGN_PARAGRAPH.CENTER
    cap_p.paragraph_format.space_before = Pt(4)
    cap_p.paragraph_format.space_after = Pt(8)
    caption_text = f"表{state.table_counter}"
    run = cap_p.add_run(caption_text)
    _set_run_font_cn(run, FONT_NAME_BODY_CN, size=FONT_SIZE_CAPTION, color="444444")


def add_code_block(doc, code_text, language="", indent=0):
    """添加代码块：单格表格包裹，整体灰底 + 圆角感边框"""
    # 一行搞定：用单格表格把所有代码包在一起
    table = doc.add_table(rows=1, cols=1)
    table.alignment = WD_TABLE_ALIGNMENT.CENTER
    # 移除表格默认样式
    table.style = "Table Grid"
    # 移除所有内边距边距
    cell = table.rows[0].cells[0]
    if indent:
        section = doc.sections[-1]
        available = section.page_width - section.left_margin - section.right_margin
        indent = min(indent, available // 2)
        table.alignment = WD_TABLE_ALIGNMENT.LEFT
        table.autofit = False
        table.columns[0].width = available - indent
        cell.width = available - indent
        tbl_indent = OxmlElement("w:tblInd")
        tbl_indent.set(qn("w:w"), str(round(indent / 635)))  # EMU → twips
        tbl_indent.set(qn("w:type"), "dxa")
        table._tbl.tblPr.insert_element_before(tbl_indent, "w:tblBorders",
                                               "w:shd", "w:tblLayout", "w:tblLook")
    # 清除默认段落
    cell.paragraphs[0].clear()

    # 语言标签（如果代码块有标注语言）
    if language:
        p_lang = cell.paragraphs[0]
        run = p_lang.add_run(f"  {language}")
        _set_run_font_simple(run, size=Pt(8), color=COLOR_CODE_LANG,
                             font_name=FONT_CODE)
        p_lang.paragraph_format.space_after = Pt(2)
        p_lang.paragraph_format.space_before = Pt(2)
        p_lang.paragraph_format.keep_with_next = True

    # 代码内容（单一段落，用换行符分隔）
    # 将代码塞入一个段落，保持行结构
    p_code = cell.add_paragraph() if language else cell.paragraphs[0]
    p_code.paragraph_format.line_spacing = 1.2
    p_code.paragraph_format.space_before = Pt(4)
    p_code.paragraph_format.space_after = Pt(4)

    # python-docx 原生保留换行和空格，无需向代码插入零宽字符。
    run = p_code.add_run(code_text)
    set_code_font(run)

    # 一页内能容纳的代码块整体分页，避免语言标签孤悬在页尾。
    table.rows[0]._tr.get_or_add_trPr().append(OxmlElement("w:cantSplit"))
    # 设置单元格底色
    set_cell_shading(cell, CODE_BLOCK_BG)
    # 设置单元格四周边框
    _set_code_cell_border(cell)

    # 缩小单元格边距
    tc_pr = cell._element.get_or_add_tcPr()
    tc_mar = OxmlElement("w:tcMar")
    for side, val in [("top", "40"), ("left", "80"), ("bottom", "40"), ("right", "80")]:
        m = OxmlElement(f"w:{side}")
        m.set(qn("w:w"), val)
        m.set(qn("w:type"), "dxa")
        tc_mar.append(m)
    tc_pr.append(tc_mar)

    doc.add_paragraph()  # 代码块后空行


def _set_code_cell_border(cell):
    """给代码块单元格设置四周边框"""
    tc_pr = cell._element.get_or_add_tcPr()
    tc_borders = OxmlElement("w:tcBorders")
    for side in ("top", "left", "bottom", "right"):
        el = OxmlElement(f"w:{side}")
        el.set(qn("w:val"), "single")
        el.set(qn("w:sz"), "4")
        el.set(qn("w:space"), "0")
        el.set(qn("w:color"), CODE_BLOCK_BORDER)
        tc_borders.append(el)
    tc_pr.append(tc_borders)


def _render_blocks(doc, blocks, footnotes=None, quote=False, level_offset=0):
    """共享正文、引用块和列表续段的渲染，保留原有块顺序与格式。"""
    indent = Cm(1.27 * level_offset)
    for block in blocks:
        kind = block[0]
        if kind == "text":
            p = (_add_quote_paragraph(doc, block[1], footnotes) if quote
                 else add_body_paragraph(doc, block[1], footnotes))
            if level_offset:
                p.paragraph_format.left_indent = indent
                p.paragraph_format.first_line_indent = 0
        elif kind == "heading":
            if quote:
                _add_quote_paragraph(doc, block[2], footnotes, bold=True)
            else:
                add_heading(doc, block[2], block[1], footnotes)
        elif kind == "unordered_list":
            for level, text in block[1]:
                add_list_item(doc, text, level=level + level_offset,
                              footnotes=footnotes, quote=quote)
        elif kind == "ordered_list":
            for level, num, text in block[1]:
                add_list_item(doc, text, level=level + level_offset, ordered=True,
                              number=num, footnotes=footnotes, quote=quote)
        elif kind == "list_content":
            _render_blocks(doc, block[2], footnotes, quote,
                           level_offset + block[1] + 1)
        elif kind == "code":
            add_code_block(doc, block[1], block[2], indent=indent)
        elif kind == "table":
            add_table(doc, block[1], block[2], block[3] if len(block) > 3 else None,
                      footnotes)
        elif kind == "blockquote":
            _render_blocks(doc, block[1], footnotes, quote=True, level_offset=level_offset)
        elif kind == "hr":
            add_horizontal_line(doc)


def add_blockquote(doc, blocks, footnotes=None):
    _render_blocks(doc, blocks, footnotes, quote=True)


def _add_quote_paragraph(doc, text, footnotes=None, bold=False):
    """引用块里的正文段落：楷体 + 左侧色条 + 浅灰底"""
    p = doc.add_paragraph()
    p.paragraph_format.line_spacing_rule = WD_LINE_SPACING.EXACTLY
    p.paragraph_format.line_spacing = BODY_LINE_SPACING_FIXED
    p.paragraph_format.left_indent = Cm(0.45)
    p.paragraph_format.right_indent = Cm(0.25)
    p.paragraph_format.space_before = Pt(3)
    p.paragraph_format.space_after = Pt(5)
    set_paragraph_shading(p, BLOCKQUOTE_BG)
    set_paragraph_left_border(p, BLOCKQUOTE_BORDER, width_pt=2)
    add_inline_runs(p, text, base_size=FONT_SIZE_BODY, base_bold=bold,
                    footnotes=footnotes, context="quote")
    return p


def add_list_item(doc, text, level=0, ordered=False, number=1, footnotes=None,
                  quote=False):
    """添加列表项（支持嵌套）；quote=True 时叠加引用块底色和左色条。"""
    context = "quote" if quote else "body"
    if ordered:
        p = doc.add_paragraph()
        indent = Cm(1.27 * (level + 1))
        p.paragraph_format.left_indent = indent
        p.paragraph_format.first_line_indent = Cm(-0.63)
        p.paragraph_format.space_after = Pt(2)
        p.alignment = WD_ALIGN_PARAGRAPH.JUSTIFY
        run = p.add_run(f"{number}. ")
        set_body_font(run, size=FONT_SIZE_BODY)
        add_inline_runs(p, text, footnotes=footnotes, context=context)
    else:
        style_name = {0: "List Bullet", 1: "List Bullet 2"}.get(level, "List Bullet 3")
        try:
            p = doc.add_paragraph(style=style_name)
        except KeyError:
            p = doc.add_paragraph(style="List Bullet")
        # 显式统一有序/无序列表缩进，避免混排时内置样式各自缩进导致层级不清。
        p.paragraph_format.left_indent = Cm(1.27 * (level + 1))
        p.paragraph_format.first_line_indent = Cm(-0.63)
        p.paragraph_format.space_after = Pt(2)
        p.alignment = WD_ALIGN_PARAGRAPH.JUSTIFY
        add_inline_runs(p, text, footnotes=footnotes, context=context)
    p.paragraph_format.line_spacing = 1.3
    if quote:
        set_paragraph_shading(p, BLOCKQUOTE_BG)
        set_paragraph_left_border(p, BLOCKQUOTE_BORDER, width_pt=2)


# ═══════════════════════════════════════════════════════════
#  Markdown 解析器
# ═══════════════════════════════════════════════════════════


def _list_indent(line):
    """返回列表项的行首列数（Tab 按 4 列展开）。"""
    expanded = line.rstrip().expandtabs(4)
    return len(expanded) - len(expanded.lstrip())


_FENCE = re.compile(r"^ {0,3}(`{3,}|~{3,})(.*)$")
_HEADING = re.compile(r"^ {0,3}(#{1,6})(?:\s+(.*)|\s*)$")
_LIST = re.compile(r"^\s*(?:[-*+]|(\d+)[.)])\s+(.*)")
_RULE = re.compile(r"^(?:(?:\*\s*){3,}|(?:-\s*){3,}|(?:_\s*){3,})$")


def _split_table_row(line):
    """只拆未转义的管道符，保留空白单元格及内联转义。"""
    cells, current = [], []
    i = 0
    line = line.strip()
    while i < len(line):
        char = line[i]
        if char == '\\' and i + 1 < len(line):
            current.extend(line[i:i + 2])
            i += 2
            continue
        if char == '|':
            cells.append(''.join(current).strip())
            current = []
        else:
            current.append(char)
        i += 1
    cells.append(''.join(current).strip())
    if len(cells) > 1 and cells[0] == '':
        cells.pop(0)
    if len(cells) > 1 and cells[-1] == '':
        cells.pop()
    return cells


def _table_header(lines, i):
    """返回 (表头, 列对齐)；不满足表格条件时返回 None。"""
    if i + 1 >= len(lines) or '|' not in lines[i]:
        return None
    headers = _split_table_row(lines[i])
    delimiters = _split_table_row(lines[i + 1])
    if (len(headers) == len(delimiters)
            and all(re.fullmatch(r':?-+:?', cell) for cell in delimiters)):
        return headers, _column_alignments(delimiters)
    return None


def _strip_front_matter(lines, max_lines=40):
    """剥离文档开头的 YAML front matter；不确定时宁可不剥，避免误删正文。"""
    if len(lines) < 3 or lines[0].strip() != '---':
        return lines
    if not re.match(r'^\s*[\w.-]+\s*:', lines[1]):
        return lines
    for end in range(2, min(len(lines), max_lines)):
        if lines[end].strip() in ('---', '...'):
            return lines[end + 1:]
    return lines


def _starts_block(lines, i, *, in_table=False):
    line = lines[i]
    stripped = line.strip()
    return bool(_FENCE.match(line) or _HEADING.match(line)
                or stripped.startswith(('>', '<!--'))
                or _RULE.fullmatch(stripped) or _LIST.match(line)
                or re.match(r'^\[\^[\w-]+\]:', stripped)
                or (not in_table and _table_header(lines, i) is not None)
                or (not in_table and i + 1 < len(lines) and stripped
                    and re.fullmatch(r'(?:={3,}|-{3,})', lines[i + 1].strip())))


def _end_of_line_break(raw):
    """行尾两个空格或反斜杠是 Markdown 硬换行，返回 (文本, 是否硬换行)。"""
    if raw.endswith("  "):
        return raw.strip(), True
    backslashes = len(raw) - len(raw.rstrip("\\"))
    if backslashes % 2:
        return raw[:-1].strip(), True
    return raw.strip(), False


def _remove_indent(line, columns):
    """仅移除指定数量的缩进列，不改变代码中的 Tab 或其余空白。"""
    pos = used = 0
    while pos < len(line) and used < columns and line[pos] in " \t":
        used += 4 - used % 4 if line[pos] == "\t" else 1
        pos += 1
    return " " * max(0, used - columns) + line[pos:]


def _fence_closing(line):
    fence = _FENCE.match(line)
    if fence is None:
        return None
    marker, info = fence.groups()
    if marker[0] == chr(96) and chr(96) in info:
        return None
    return re.compile(r'^ {0,3}' + re.escape(marker[0])
                      + '{' + str(len(marker)) + r',}\s*$')


def _parse_list(lines, i):
    """连续或松散列表共享层级、顺序编号和列表项的内容归属。"""
    blocks, notes, stack = [], {}, []
    root_indent = _list_indent(lines[i])
    current = None
    hard = False

    while i < len(lines):
        line = lines[i]
        item = _LIST.match(line)
        if item and not _RULE.fullmatch(line.strip()):
            indent = _list_indent(line)
            if indent < root_indent:
                break
            number, raw_text = item.groups()
            ordered = number is not None
            while stack and stack[-1]["indent"] > indent:
                stack.pop()
            if not stack or stack[-1]["indent"] < indent:
                stack.append({"indent": indent, "ordered": ordered,
                              "next": int(number) if ordered else None})
            elif stack[-1]["ordered"] != ordered:
                stack[-1].update(ordered=ordered, next=int(number) if ordered else None)
            entry = stack[-1]
            entry["content"] = len(line[:item.start(2)].expandtabs(4))
            level = len(stack) - 1
            text, hard = _end_of_line_break(raw_text)
            kind = "ordered_list" if ordered else "unordered_list"
            if not blocks or blocks[-1][0] != kind:
                blocks.append((kind, []))
            if ordered:
                item_number = entry["next"]
                entry["next"] += 1
                blocks[-1][1].append((level, item_number, text))
            else:
                blocks[-1][1].append((level, text))
            current = blocks[-1][1]
            i += 1
            continue

        if not stack:
            break
        # 空行后仍可能是同一列表或某个父项的独立续段，不能据此重置编号/缩进栈。
        separated = not line.strip()
        j = i
        while j < len(lines) and not lines[j].strip():
            j += 1
        if j == len(lines):
            i = j
            break
        if _LIST.match(lines[j]) and not _RULE.fullmatch(lines[j].strip()):
            if _list_indent(lines[j]) >= root_indent:
                i = j
                continue
            break

        indent = _list_indent(lines[j])
        # Markdown 续段应至少缩进到项目正文；接受常见的两列缩进写法。
        while stack and indent < min(stack[-1]["content"], stack[-1]["indent"] + 2):
            stack.pop()
            current = None
        if not stack:
            break
        entry = stack[-1]
        level = len(stack) - 1
        content_indent = min(entry["content"], indent)
        min_indent = min(entry["content"], entry["indent"] + 2)
        fragment = []
        closing = None
        while j < len(lines):
            raw = lines[j]
            if raw.strip() and _list_indent(raw) < min_indent:
                break
            if (closing is None and _LIST.match(raw)
                    and not _RULE.fullmatch(raw.strip())):
                break
            normalized = _remove_indent(raw, content_indent)
            fragment.append(normalized)
            if closing is not None:
                if closing.fullmatch(normalized):
                    closing = None
            else:
                closing = _fence_closing(normalized)
            j += 1
        if not fragment:
            break
        children, child_notes = parse_md("\n".join(fragment))
        notes.update(child_notes)
        if not separated and current is not None and children and children[0][0] == "text":
            # 紧跟列表项的普通续行是同一段；围栏、表格等保留为独立块。
            last = current[-1]
            current[-1] = (*last[:-1], last[-1] + ("<br>" if hard else " ") + children.pop(0)[1])
        if children:
            blocks.append(("list_content", level, children))
            current = None
        i = j

    return blocks, notes, i


def parse_md(md_text):
    blocks = []
    footnotes = {}
    lines = _strip_front_matter(md_text.lstrip("\ufeff").splitlines())
    i = 0

    while i < len(lines):
        line = lines[i]
        stripped = line.strip()

        # 缩进代码块（4 空格或 Tab）；前面的段落或列表会先吃掉续行，能走到这里就是块首。
        if stripped and line.startswith(("    ", "\t")):
            code_lines = []
            while i < len(lines):
                current = lines[i]
                if current.startswith("\t"):
                    code_lines.append(current[1:])
                elif current.startswith("    "):
                    code_lines.append(current[4:])
                elif not current.strip():
                    code_lines.append("")
                else:
                    break
                i += 1
            while code_lines and not code_lines[-1].strip():
                code_lines.pop()
            blocks.append(("code", "\n".join(code_lines), ""))
            continue

        # 块注释后的可见内容仍需处理。
        if stripped.startswith("<!--"):
            while i < len(lines) and "-->" not in lines[i]:
                i += 1
            if i < len(lines):
                lines[i] = lines[i].split("-->", 1)[1]
                if lines[i].strip():
                    continue
            i += 1
            continue

        # 脚注定义
        fn_m = re.match(r"^\[\^([\w-]+)\]:\s*(.*)", stripped)
        if fn_m:
            fn_id, fn_text = fn_m.group(1), fn_m.group(2)
            i += 1
            while i < len(lines) and lines[i].startswith("  "):
                fn_text += " " + lines[i].strip()
                i += 1
            footnotes[fn_id] = fn_text
            continue

        # 闭合围栏必须与开围栏同字符、至少同长度，且之后只能有空白。
        closing = _fence_closing(line)
        if closing is not None:
            language = _FENCE.match(line).group(2).strip()
            indent = _list_indent(line)
            code_lines = []
            i += 1
            while i < len(lines) and not closing.fullmatch(lines[i]):
                code_lines.append(_remove_indent(lines[i], indent))
                i += 1
            blocks.append(("code", "\n".join(code_lines), language))
            if i < len(lines):
                i += 1
            continue

        h_m = _HEADING.match(line)
        if h_m:
            level = len(h_m.group(1))
            title = re.sub(r'\s+#+\s*$', '', h_m.group(2) or '').strip()
            blocks.append(("heading", level, title))
            i += 1
            continue

        # Setext 标题
        if i + 1 < len(lines) and stripped and re.match(r"^[=]{3,}$", lines[i + 1].strip()):
            blocks.append(("heading", 1, stripped))
            i += 2
            continue
        if i + 1 < len(lines) and stripped and re.match(r"^[-]{3,}$", lines[i + 1].strip()) and not re.match(r"^[-*]\s", stripped):
            blocks.append(("heading", 2, stripped))
            i += 2
            continue

        # 表格允许省略首尾管道符；严格校验分隔行，避免误吞正文。
        table_head = _table_header(lines, i)
        if table_head is not None:
            headers, aligns = table_head
            i += 2
            rows = []
            while (i < len(lines) and lines[i].strip() and "|" in lines[i]
                   and not _starts_block(lines, i, in_table=True)):
                rows.append(_split_table_row(lines[i]))
                i += 1
            blocks.append(("table", headers, rows, aligns))
            continue

        # 水平线
        if _RULE.fullmatch(stripped):
            blocks.append(("hr",))
            i += 1
            continue

        # 引用块整体重新解析，里面的列表、代码、表格按原样保留。
        if stripped.startswith(">"):
            quote_lines = []
            while i < len(lines) and lines[i].lstrip().startswith('>'):
                quote_lines.append(re.sub(r'^> ?', '', lines[i].lstrip()))
                i += 1
            quoted, notes = parse_md("\n".join(quote_lines))
            footnotes.update(notes)
            blocks.append(("blockquote", quoted))
            continue

        # 连续、松散及嵌套列表。
        if _LIST.match(line):
            items, notes, i = _parse_list(lines, i)
            blocks.extend(items)
            footnotes.update(notes)
            continue

        # 普通文本；行尾两个空格或反斜杠转为硬换行。
        if stripped:
            text, hard = _end_of_line_break(line)
            para = text
            i += 1
            while (i < len(lines) and lines[i].strip()
                   and not _starts_block(lines, i)):
                text, next_hard = _end_of_line_break(lines[i])
                para += ("<br>" if hard else " ") + text
                hard = next_hard
                i += 1
            blocks.append(("text", para))
            continue

        i += 1

    return blocks, footnotes


# ═══════════════════════════════════════════════════════════
#  文档构建
# ═══════════════════════════════════════════════════════════


def build_docx(blocks, footnotes, with_cover=False, with_numbering=False,
               with_header=False, with_footer=False, base_dir=None, fallback_title="文档"):
    doc = Document()
    if base_dir is not None:
        _state(doc.part).base_dir = Path(base_dir).resolve()

    # 页面设置 A4
    section = doc.sections[0]
    section.page_width = Cm(21)
    section.page_height = Cm(29.7)
    section.top_margin = Cm(3.7)
    section.bottom_margin = Cm(3.5)
    section.left_margin = Cm(2.8)
    section.right_margin = Cm(2.6)
    section.header_distance = Cm(2.5)
    section.footer_distance = Cm(2.5)

    # 无一级标题时优先沿用正文标题，再回退到输入文件名。
    headings = [b for b in _heading_blocks(blocks) if b[2]]
    title = next((b[2] for b in headings if b[1] == 1),
                 headings[0][2] if headings else '')
    doc_title = _plain_heading_text(title).strip() or fallback_title
    doc.core_properties.title = doc_title
    doc.core_properties.author = ""
    _register_heading_bookmarks(doc, blocks)
    if with_cover:
        # 封面页使用独立的第一页页眉
        section.different_first_page_header_footer = True
        add_cover_page(doc, doc_title)
        add_toc(doc, blocks)

    # ── 页眉（可选，--header 参数开启）──
    if with_header:
        _add_header(section, title=doc_title)

    # ── 页脚页码（可选，--footer 参数开启）──
    if with_footer:
        _add_page_number(section)

    # ── 标题自动编号（仅当 --numbering 开启，且原文无手动编号时）──
    if with_numbering and not _detect_existing_numbering(blocks):
        _setup_heading_numbering(doc)

    # ── 正文 ──
    _render_blocks(doc, blocks, footnotes)

    # ── 脚注附录 ──
    if footnotes:
        doc.add_paragraph()
        add_horizontal_line(doc)
        h = doc.add_heading(level=3)
        p_pr = h._element.get_or_add_pPr()
        p_spacing = p_pr.find(qn("w:spacing"))
        if p_spacing is None:
            p_spacing = OxmlElement("w:spacing")
            p_pr.append(p_spacing)
        run = h.add_run("注释")
        _set_run_font_cn(run, FONT_NAME_SECTION_CN, bold=True,
                         size=FONT_SIZE_BODY, color=COLOR_HEADING_3)
        h.paragraph_format.space_before = Pt(12)
        h.paragraph_format.space_after = Pt(6)
        for fn_id, fn_text in footnotes.items():
            p = doc.add_paragraph()
            p.paragraph_format.space_after = Pt(2)
            p.paragraph_format.first_line_indent = Cm(0.74)
            p.alignment = WD_ALIGN_PARAGRAPH.JUSTIFY
            run = p.add_run(f"[{fn_id}] ")
            _set_run_font_simple(run, bold=True, size=FONT_SIZE_FOOTNOTE,
                                 color="666666")
            add_inline_runs(p, fn_text, base_size=FONT_SIZE_FOOTNOTE, context="body")

    return doc


# ═══════════════════════════════════════════════════════════
#  CLI 入口
# ═══════════════════════════════════════════════════════════


def _publish_output(pending: Path, target: Path, overwrite: bool):
    """在目标文件系统发布完整产物；默认原子拒绝覆盖。"""
    if overwrite:
        pending.replace(target)
    else:
        # 同目录临时文件，硬链接创建本身是原子的；已存在目标不会被改写。
        os.link(pending, target)


def main():
    parser = argparse.ArgumentParser(
        description="Markdown → Word (.docx) 转换工具 —— 中文专业报告模板",
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    parser.add_argument("input", help="输入 Markdown 文件路径")
    parser.add_argument("-o", "--output", help="输出 Word 文件路径（默认与输入同名 .docx）")
    parser.add_argument(
        "--cover", action="store_true",
        help="生成自动封面 + 目录（默认不生成）"
    )
    parser.add_argument(
        "--numbering", action="store_true",
        help="标题自动编号（检测到原文已有编号时自动跳过）"
    )
    parser.add_argument(
        "--header", action="store_true",
        help="添加页眉（文档标题）"
    )
    parser.add_argument(
        "--footer", action="store_true",
        help="添加页脚（第 X 页）"
    )
    parser.add_argument(
        "--pdf", action="store_true",
        help="同时生成 PDF（Windows WPS 或已安装的 LibreOffice）"
    )
    parser.add_argument("--overwrite", action="store_true", help="允许覆盖已存在的输出文件")
    args = parser.parse_args()

    input_path = Path(args.input)
    if not input_path.is_file():
        parser.error(f"找不到文件 {input_path}")

    output_path = Path(args.output) if args.output else input_path.with_suffix(".docx")
    if output_path.suffix.lower() != ".docx":
        parser.error("输出文件必须使用 .docx 扩展名")
    targets = [output_path]
    if args.pdf:
        targets.append(output_path.with_suffix(".pdf"))
    for target in targets:
        if (target.resolve() == input_path.resolve()
                or (target.exists() and target.samefile(input_path))):
            parser.error("输出路径不能覆盖输入文件")
        if not args.overwrite and (target.exists() or target.is_symlink()):
            parser.error(f"输出已存在: {target}（指定新路径或使用 --overwrite）")

    try:
        md_text = input_path.read_text(encoding="utf-8-sig")
        blocks, footnotes = parse_md(md_text)
        doc = build_docx(blocks, footnotes, with_cover=args.cover,
                         with_numbering=args.numbering,
                         with_header=args.header, with_footer=args.footer,
                         base_dir=input_path.resolve().parent, fallback_title=input_path.stem)
        output_path.parent.mkdir(parents=True, exist_ok=True)
        # 在同一文件系统写完再替换。显式管理文件句柄，写入异常时也可清理临时文件。
        with TemporaryDirectory(dir=output_path.parent) as staging:
            pending = Path(staging) / "output.docx"
            with pending.open("wb") as stream:
                doc.save(stream)
            with ZipFile(pending) as archive:
                if "word/document.xml" not in archive.namelist():
                    raise ValueError("生成的 DOCX 缺少正文")
            _publish_output(pending, output_path, args.overwrite)
    except (OSError, ValueError, BadZipFile) as exc:
        print(f"错误: 转换失败: {exc}", file=sys.stderr)
        return 1
    print(f"已生成: {output_path}")

    # 可选 PDF 导出；失败仍保留已生成的 DOCX。
    if args.pdf:
        if not _convert_to_pdf(str(output_path), overwrite=args.overwrite):
            return 1
    return 0


def _find_soffice():
    """优先使用 PATH 中的 LibreOffice，并兼容常见的桌面安装路径。"""
    names = ("soffice.com", "soffice.exe", "soffice", "libreoffice") if sys.platform == "win32" else ("soffice", "libreoffice")
    for name in names:
        if path := shutil.which(name):
            return path
    candidates = []
    if sys.platform == "darwin":
        candidates = [Path("/Applications"), Path.home() / "Applications"]
        candidates = [root / "LibreOffice.app/Contents/MacOS/soffice" for root in candidates]
    elif sys.platform == "win32":
        candidates = [Path(root) / "LibreOffice/program/soffice.com"
                      for key in ("ProgramFiles", "ProgramFiles(x86)")
                      if (root := os.environ.get(key))]
    return next((str(path) for path in candidates if path.is_file()), None)


def _export_wps_pdf(docx_path, pending):
    """使用独立 WPS 实例，按反向顺序关闭文档和应用。"""
    import win32com.client

    with ExitStack() as cleanup:
        app = win32com.client.DispatchEx("Kwps.Application")
        cleanup.callback(app.Quit)
        app.Visible = False
        doc = app.Documents.Open(str(docx_path))
        cleanup.callback(doc.Close, False)
        doc.Fields.Update()
        doc.ExportAsFixedFormat(str(pending), 17)  # wdExportFormatPDF


def _libreoffice_env():
    """macOS 某些无头构建默认仅看内置字体，显式复用已安装的系统 Fontconfig。"""
    env = os.environ.copy()
    if sys.platform == "darwin" and not (env.get("FONTCONFIG_FILE") or env.get("FONTCONFIG_PATH")):
        for root in (Path("/opt/homebrew/etc/fonts"), Path("/usr/local/etc/fonts"), Path("/etc/fonts")):
            config = root / "fonts.conf"
            if config.is_file():
                env.update(FONTCONFIG_FILE=str(config), FONTCONFIG_PATH=str(root))
                break
    return env


def _export_libreoffice_pdf(docx_path, staging, soffice):
    """独立 headless profile，避免复用正在运行的 LibreOffice 实例。"""
    command = [
        soffice, "-env:UserInstallation=" + (staging / "profile").as_uri(),
        "--headless", "--convert-to", "pdf:writer_pdf_Export",
        "--outdir", str(staging), str(docx_path),
    ]
    # 日志写盘，避免大输出占用内存；超时后仅终止本次启动的进程组。
    log_path = staging / "conversion.log"
    with log_path.open("wb") as log, subprocess.Popen(
            command, stdout=log, stderr=subprocess.STDOUT, env=_libreoffice_env(),
            start_new_session=sys.platform != "win32") as process:
        try:
            code = process.wait(timeout=120)
        except subprocess.TimeoutExpired:
            if sys.platform == "win32":
                process.kill()
            else:
                try:
                    os.killpg(process.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
            process.wait()
            raise TimeoutError("LibreOffice 转换超过 120 秒") from None
    pending = staging / (docx_path.stem + ".pdf")
    if code != 0 or not pending.is_file():
        with log_path.open("rb") as log:
            log.seek(max(0, log_path.stat().st_size - 2048))
            details = log.read().decode("utf-8", errors="replace").strip()
        raise RuntimeError(f"LibreOffice 未生成 PDF（退出码 {code}）"
                           + (f": {details}" if details else ""))
    return pending


def _validate_pdf(pending):
    """仅核对本次输出，避免误认旧 PDF 或接受截断文件。"""
    with pending.open("rb") as stream:
        if stream.read(5) != b"%PDF-":
            raise ValueError("导出文件缺少 PDF 文件头")
        stream.seek(max(0, pending.stat().st_size - 1024))
        if not stream.read().rstrip().endswith(b"%%EOF"):
            raise ValueError("PDF 导出不完整")


def _convert_to_pdf(docx_path, overwrite=False):
    """Windows 优先使用 WPS；其他平台及 WPS 失败时可用 LibreOffice。"""
    docx_path = Path(os.path.abspath(docx_path))
    pdf_path = docx_path.with_suffix(".pdf")
    if not overwrite and os.path.lexists(pdf_path):
        print(f"PDF 转换失败: 输出已存在: {pdf_path}", file=sys.stderr)
        return False
    engines = ["WPS"] if sys.platform == "win32" else []
    soffice = _find_soffice()
    if soffice:
        engines.append("LibreOffice")
    errors = []
    for engine in engines:
        try:
            # 每个后端采用新目录，后端失败不得复用不完整的输出。
            with TemporaryDirectory(dir=pdf_path.parent) as path:
                staging = Path(path)
                try:
                    if engine == "WPS":
                        pending = staging / "output.pdf"
                        _export_wps_pdf(docx_path, pending)
                    else:
                        pending = _export_libreoffice_pdf(docx_path, staging, soffice)
                    _validate_pdf(pending)
                except Exception as exc:
                    errors.append(f"{engine}: {exc}")
                    continue
                # 发布失败属于目标文件错误，不是导出引擎错误，不尝试覆盖或换后端。
                _publish_output(pending, pdf_path, overwrite)
        except OSError as exc:
            print(f"PDF 转换失败: {exc}", file=sys.stderr)
            return False
        if errors:
            print(f"PDF 已改用 {engine}（{'；'.join(errors)}）", file=sys.stderr)
        print(f"已生成: {pdf_path}（{engine}）")
        return True
    reason = "；".join(errors) if errors else "未找到 LibreOffice"
    print(f"PDF 转换失败: {reason}。请检查 WPS/pywin32（Windows）或 LibreOffice 是否可用。", file=sys.stderr)
    return False


if __name__ == "__main__":
    sys.stdout.reconfigure(errors="backslashreplace")
    sys.stderr.reconfigure(errors="backslashreplace")
    sys.exit(main())
