import io
import unittest
from zipfile import ZipFile

from docx import Document
from openpyxl import Workbook
from pypdf import PdfWriter

from engine_registry import ParseError
from parser.v1 import parser_pb2 as pb
from parsers import DEFAULT_REGISTRY

parse = DEFAULT_REGISTRY.parse


class ParserTest(unittest.TestCase):
    def test_markdown_hierarchy_ignores_code_fence(self):
        raw = "# 财务\n## 差旅\n```python\n# 这是注释\n    pass\n```\n报销\n## 差旅\n另一个章节"
        blocks = parse("制度.md", raw.encode()).blocks
        self.assertEqual([block.kind for block in blocks], [pb.BLOCK_KIND_HEADING, pb.BLOCK_KIND_HEADING,
                         pb.BLOCK_KIND_CODE, pb.BLOCK_KIND_PARAGRAPH, pb.BLOCK_KIND_HEADING, pb.BLOCK_KIND_PARAGRAPH])
        self.assertEqual(list(blocks[3].source.heading_path), ["财务", "差旅"])
        self.assertIn("\n    pass\n", blocks[2].text)
        self.assertEqual(blocks[3].source.line, 7)

    def test_markdown_source(self):
        result = parse("handbook.md", "# 手册\n\n第 2 节".encode())
        self.assertEqual(result.blocks[1].text, "第 2 节")
        self.assertEqual(result.blocks[1].source.line, 3)
        self.assertEqual(result.blocks[1].source.heading, "手册")

    def test_docx_table_in_original_order(self):
        from docx.oxml import OxmlElement

        document = Document()
        document.add_heading("制度", level=1)
        table = document.add_table(rows=1, cols=1)
        table.cell(0, 0).text = "条款"
        table.rows[0]._tr.get_or_add_trPr().append(OxmlElement("w:tblHeader"))
        document.add_paragraph("正文")
        document.add_table(rows=1, cols=1).cell(0, 0).text = "另一表"
        output = io.BytesIO()
        document.save(output)
        blocks = parse("手册.docx", output.getvalue()).blocks
        self.assertEqual([block.text for block in blocks], ["制度", "条款", "正文", "另一表"])
        self.assertEqual(blocks[1].source.heading, "制度")
        self.assertEqual(blocks[1].kind, pb.BLOCK_KIND_TABLE_ROW)
        self.assertEqual(blocks[1].table_id, 1)
        self.assertTrue(blocks[1].table_header)
        self.assertEqual(blocks[2].source.paragraph, 2)
        self.assertEqual(blocks[3].table_id, 2)

    def test_xlsx_source(self):
        workbook = Workbook()
        workbook.active.title = "记录"
        workbook.active.append([None, None])
        workbook.active.append(["编号", 42])
        workbook.create_sheet("另一表").append(["首行", 1])
        output = io.BytesIO()
        workbook.save(output)
        block, other = parse("记录.xlsx", output.getvalue()).blocks
        self.assertEqual((block.text, block.source.sheet, block.source.row), ("编号 | 42", "记录", 2))
        self.assertEqual(block.column_count, 2)
        self.assertFalse(block.table_header)
        self.assertNotEqual(block.table_id, other.table_id)

    def test_pdf_preserves_original_page_number(self):
        from pypdf.generic import DecodedStreamObject, DictionaryObject, NameObject

        writer = PdfWriter()
        writer.add_blank_page(300, 300)
        page = writer.add_blank_page(300, 300)
        stream = DecodedStreamObject()
        stream.set_data(b"BT /F1 16 Tf 10 200 Td (employee handbook) Tj ET")
        font = DictionaryObject({
            NameObject("/Type"): NameObject("/Font"),
            NameObject("/Subtype"): NameObject("/Type1"),
            NameObject("/BaseFont"): NameObject("/Helvetica"),
        })
        page[NameObject("/Resources")] = DictionaryObject({
            NameObject("/Font"): DictionaryObject({NameObject("/F1"): font}),
        })
        page[NameObject("/Contents")] = stream
        output = io.BytesIO()
        writer.write(output)
        block = parse("handbook.pdf", output.getvalue()).blocks[0]
        self.assertEqual((block.text, block.source.page), ("employee handbook", 2))

    def test_xlsx_named_tables_on_one_sheet(self):
        from openpyxl.worksheet.table import Table

        workbook = Workbook()
        sheet = workbook.active
        sheet.append(["金额", "审批人", None, "部门", "负责人"])
        sheet.append([3000, "经理", None, "财务部", "张三"])
        sheet.add_table(Table(displayName="Expenses", ref="A1:B2"))
        sheet.add_table(Table(displayName="Departments", ref="D1:E2"))
        output = io.BytesIO()
        workbook.save(output)
        first, second, data_a, data_b = parse("并列表.xlsx", output.getvalue()).blocks
        self.assertNotEqual(first.table_id, second.table_id)
        self.assertEqual((first.table_id, second.table_id), (data_a.table_id, data_b.table_id))
        self.assertEqual((first.text, second.text), ("金额 | 审批人", "部门 | 负责人"))
        self.assertTrue(first.table_header and second.table_header)
        self.assertFalse(data_a.table_header or data_b.table_header)
        self.assertEqual((data_a.source.row, data_b.source.row), (2, 2))

    def test_invalid_and_oversized_unpacked_office_input(self):
        with self.assertRaises(ParseError):
            parse("handbook.docx", b"invalid file")
        raw = io.BytesIO()
        with ZipFile(raw, mode="w", compression=8) as archive:
            archive.writestr("word/document.xml", "a" * ((48 << 20) + 1))
        with self.assertRaisesRegex(ParseError, "解包"):
            parse("handbook.docx", raw.getvalue())


if __name__ == "__main__":
    unittest.main()
