import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

from engine_registry import ParseCanceled, ParseError
from parser.v1 import parser_pb2 as pb
from pdf_preview import preview_pdf


@unittest.skipUnless(shutil.which("pdfinfo") and shutil.which("pdftoppm"), "测试需要 Poppler")
class PDFPreviewTest(unittest.TestCase):
    def setUp(self) -> None:
        self.pdf = Path(__file__).resolve().parents[1] / "internal/ingest/testdata/two-page-preview.pdf"

    def test_preview_counts_blank_tail_and_renders_only_requested_page(self) -> None:
        # 1. 总页数包含空白尾页，查页数或访问越界时均不生成图片。
        info = preview_pdf(self.pdf, 0)
        self.assertEqual((info.page_count, info.png), (2, b""))
        missing = preview_pdf(self.pdf, 3)
        self.assertEqual((missing.page_count, missing.png), (2, b""))
        # 2. 内容页及空白页都是合法 PNG，两页分别渲染。
        first = preview_pdf(self.pdf, 1)
        last = preview_pdf(self.pdf, 2)
        self.assertTrue(first.png.startswith(b"\x89PNG\r\n\x1a\n"))
        self.assertTrue(last.png.startswith(b"\x89PNG\r\n\x1a\n"))
        self.assertNotEqual(first.png, last.png)

    def test_preview_respects_cancel_and_validates_input(self) -> None:
        with self.assertRaises(ParseCanceled):
            preview_pdf(self.pdf, 1, lambda: False)
        with tempfile.TemporaryDirectory() as directory:
            malformed = Path(directory) / "invalid.pdf"
            malformed.write_bytes(b"invalid")
            with self.assertRaises(ParseError):
                preview_pdf(malformed, 1)

    def test_sandbox_entrypoint_uses_same_preview_contract(self) -> None:
        # 1. 使用沙盒的一次性命令入口，确认产物能按共享 Protobuf 解码。
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory) / "result.pb"
            task = Path(__file__).with_name("sandbox_task.py").resolve()
            subprocess.run(
                [sys.executable, str(task), "--input", str(self.pdf), "--filename", "preview.pdf",
                 "--output", str(output), "--preview-page", "2"],
                check=True, capture_output=True, timeout=20,
            )
            result = pb.PDFPreviewResponse.FromString(output.read_bytes())
        self.assertEqual(result.page_count, 2)
        self.assertEqual(result.png, preview_pdf(self.pdf, 2).png)
