import io
import re
from dataclasses import dataclass
from typing import Iterator
from zipfile import BadZipFile, ZipFile

from docx import Document
from docx.oxml.ns import qn
from docx.table import Table
from openpyxl import load_workbook
from openpyxl.packaging.relationship import get_dependents, get_rels_path
from openpyxl.utils.cell import range_boundaries
from openpyxl.worksheet._read_only import ReadOnlyWorksheet
from openpyxl.worksheet.table import Table as ExcelTable
from openpyxl.xml.functions import fromstring
from pypdf import PdfReader

from engine_registry import EngineSpec, ParseError, ParserRegistry
from parser.v1 import parser_pb2 as pb

MAX_PAGES = 400


def _heading_path(stack: list[tuple[int, str]], level: int, title: str) -> list[str]:
    """按标题层级更新当前章节路径。"""
    while stack and stack[-1][0] >= level:
        stack.pop()
    stack.append((level, title))
    return [name for _, name in stack]


def _text(raw: bytes, markdown: bool = False) -> Iterator[pb.Block]:
    """提取正文、ATX 标题和围栏代码块，保留原件行号。"""
    # 1. 校验文本，初始化 Markdown 结构状态。
    text = raw.decode("utf-8-sig")
    if "\0" in text:
        raise ParseError("文件包含二进制内容")
    stack: list[tuple[int, str]] = []
    path: list[str] = []
    code: list[str] = []
    marker, start = "", 0
    # 2. 代码围栏内保持缩进，不将代码注释误识别为标题。
    for number, original in enumerate(text.splitlines(), 1):
        if code:
            code.append(original)
            if re.fullmatch(r" {0,3}" + re.escape(marker[0]) + "{" + str(len(marker)) + r",}[ \t]*", original):
                yield pb.Block(text="\n".join(code), kind=pb.BLOCK_KIND_CODE,
                               source=pb.Source(line=start, heading_path=path, heading=path[-1] if path else ""))
                code = []
            continue
        opener = re.match(r"^ {0,3}(`{3,}|~{3,})(.*)$", original) if markdown else None
        if opener and (opener[1][0] != "`" or "`" not in opener[2]):
            marker, start, code = opener[1], number, [original]
            continue
        line = original.strip()
        if not line:
            continue
        match = re.match(r"^ {0,3}(#{1,6})[ \t]+(.+)$", original) if markdown else None
        level = 0
        if match:
            level = len(match[1])
            title = re.sub(r"[ \t]+#+[ \t]*$", "", match[2]).strip()
            path = _heading_path(stack, level, title[:250])
        yield pb.Block(text=line, heading_level=level,
                       kind=pb.BLOCK_KIND_HEADING if level else pb.BLOCK_KIND_PARAGRAPH,
                       source=pb.Source(heading=path[-1] if path else "", heading_path=path, line=number))
    if code:
        yield pb.Block(text="\n".join(code), kind=pb.BLOCK_KIND_CODE,
                       source=pb.Source(line=start, heading_path=path, heading=path[-1] if path else ""))


def _check_office_zip(raw, prefix):
    try:
        with ZipFile(io.BytesIO(raw)) as archive:
            items = archive.infolist()
            if len(items) > 2000 or sum(item.file_size for item in items) > 48 << 20:
                raise ParseError("Office 文件解包后超出大小限制")
            if not any(item.filename.startswith(prefix) for item in items):
                raise ParseError("Office 文件内容与扩展名不符")
    except BadZipFile as exc:
        raise ParseError("无法读取 Office 文件") from exc


def _docx(raw: bytes) -> Iterator[pb.Block]:
    """按原件顺序提取 Word 段落、标题、表实例和显式表头。"""
    _check_office_zip(raw, "word/")
    stack: list[tuple[int, str]] = []
    path: list[str] = []
    table, paragraph = 0, 0
    # 1. 保持正文段落与表的原始交错顺序。
    for item in Document(io.BytesIO(raw)).iter_inner_content():
        if isinstance(item, Table):
            table += 1
            for number, row in enumerate(item.rows, 1):
                cells = [cell.text.strip() for cell in row.cells]
                if any(cells):
                    # 1.1 仅使用 Word 明确标注的重复标题行。
                    properties = row._tr.trPr
                    header = properties.find(qn("w:tblHeader")) if properties is not None else None
                    marked = header is not None and header.get(qn("w:val"), "true") not in ("0", "false", "off")
                    yield pb.Block(text=" | ".join(cells), kind=pb.BLOCK_KIND_TABLE_ROW,
                                   table_id=table, table_header=marked, column_count=len(cells),
                                   source=pb.Source(heading=path[-1] if path else "", heading_path=path, row=number))
        else:
            paragraph += 1
            text = item.text.strip()
            if not text:
                continue
            style = re.fullmatch(r"Heading ([1-9])", item.style.name or "") if item.style else None
            level = int(style[1]) if style else 0
            if level:
                path = _heading_path(stack, level, text[:250])
            yield pb.Block(text=text, heading_level=level,
                           kind=pb.BLOCK_KIND_HEADING if level else pb.BLOCK_KIND_PARAGRAPH,
                           source=pb.Source(heading=path[-1] if path else "", heading_path=path, paragraph=paragraph))


@dataclass(frozen=True)
class _ExcelRange:
    left: int       # 从 1 开始的第一列。
    top: int        # 从 1 开始的第一行。
    right: int      # 包含该列。
    bottom: int     # 包含该行。
    headers: int    # 原件声明的首部表头行数。


def _excel_tables(sheet: ReadOnlyWorksheet) -> list[_ExcelRange]:
    """读取只读工作表的原生 Table 定义，不加载常规可编辑工作簿。"""
    # 1. openpyxl 的只读工作表不公开 tables，从它已解析的包路径读取内部关系。
    archive = sheet.parent._archive
    try:
        relations = get_dependents(archive, get_rels_path(sheet._worksheet_path))
    except KeyError:
        return []
    ranges: list[_ExcelRange] = []
    # 2. 仅读取包内 Table 元数据，不解析或访问外部关系。
    for relation in relations:
        if relation.TargetMode == "External" or not relation.Type.endswith("/table"):
            continue
        table = ExcelTable.from_tree(fromstring(archive.read(relation.target)))
        left, top, right, bottom = range_boundaries(table.ref)
        headers = table.headerRowCount if table.headerRowCount is not None else 1
        if not all((left, top, right, bottom)) or not (left <= right <= 512 and top <= bottom <= 50_000):
            raise ParseError("Excel 表定义超出解析范围")
        if not 0 <= headers <= bottom - top + 1 or len(ranges) >= 256:
            raise ParseError("Excel 表头或表数量超出解析范围")
        ranges.append(_ExcelRange(left, top, right, bottom, headers))
    return sorted(ranges, key=lambda table: table.left)


def _xlsx(raw: bytes) -> Iterator[pb.Block]:
    """解析 Excel 原生表与普通数据区域，保留工作表和原件行号。"""
    _check_office_zip(raw, "xl/")
    workbook = load_workbook(io.BytesIO(raw), read_only=True, data_only=True, keep_links=False)
    table_id = 0

    def next_table_id() -> int:
        nonlocal table_id
        table_id += 1
        return table_id

    try:
        for sheet in workbook.worksheets:
            if (sheet.max_column or 0) > 512 or (sheet.max_row or 0) > 50_000:
                raise ParseError("工作表行列超出首批解析限制")
            # 1. 为原生 Table 分配稳定实例号；普通区域按列范围隔离。
            native = [(bounds, next_table_id()) for bounds in _excel_tables(sheet)]
            plain: dict[tuple[int, int], int] = {}
            for number, row in enumerate(sheet.iter_rows(values_only=True), 1):
                if number > 50_000 or len(row) > 512:
                    raise ParseError("工作表行列超出首批解析限制")
                if not any(value is not None for value in row):
                    plain.clear()
                    continue
                # 2. 按从左到右输出同一行的原生表和非表区域，拒绝重叠表定义。
                groups: list[tuple[int, int, int, bool]] = []
                cursor = 0
                for bounds, identity in native:
                    if not bounds.top <= number <= bounds.bottom:
                        continue
                    if bounds.left - 1 < cursor:
                        raise ParseError("Excel 工作表包含重叠的表范围")
                    if cursor < bounds.left - 1:
                        groups.append((cursor, bounds.left - 1, 0, False))
                    groups.append((bounds.left - 1, bounds.right, identity, number < bounds.top + bounds.headers))
                    cursor = bounds.right
                if cursor < len(row):
                    groups.append((cursor, len(row), 0, False))
                for first, end, identity, marked in groups:
                    cells = row[first:end]
                    if not any(value is not None for value in cells):
                        continue
                    if not identity:
                        key = (first, end)
                        if key not in plain:
                            plain[key] = next_table_id()
                        identity = plain[key]
                    text = " | ".join("" if value is None else str(value) for value in cells)
                    yield pb.Block(text=text, kind=pb.BLOCK_KIND_TABLE_ROW, table_id=identity,
                                   table_header=marked, column_count=len(cells), source=pb.Source(sheet=sheet.title, row=number))
    finally:
        workbook.close()


def _pdf(raw: bytes) -> Iterator[pb.Block]:
    """解析有文本层的 PDF，逐页返回正文及原件页号。"""
    if not raw.startswith(b"%PDF-"):
        raise ParseError("PDF 文件签名不匹配")
    reader = PdfReader(io.BytesIO(raw))
    if reader.is_encrypted:
        raise ParseError("需要先解密 PDF 文件")
    if len(reader.pages) > MAX_PAGES:
        raise ParseError("PDF 页数超出解析限制")
    for number, page in enumerate(reader.pages, 1):
        text = (page.extract_text() or "").strip()
        if text:
            yield pb.Block(text=text, kind=pb.BLOCK_KIND_PARAGRAPH, source=pb.Source(page=number))


def _markdown(raw: bytes) -> Iterator[pb.Block]:
    """按 Markdown 章节、代码围栏和原始行号输出 IR。"""
    return _text(raw, markdown=True)


BUILTIN_ENGINES = (
    EngineSpec("text_v1", 1, (".txt",), lambda: _text),
    EngineSpec("markdown_v1", 1, (".md",), lambda: _markdown),
    EngineSpec("docx_v1", 1, (".docx",), lambda: _docx),
    EngineSpec("xlsx_v1", 1, (".xlsx",), lambda: _xlsx),
    EngineSpec("pdf_text_v1", 1, (".pdf",), lambda: _pdf),
)

DEFAULT_REGISTRY = ParserRegistry(BUILTIN_ENGINES)
