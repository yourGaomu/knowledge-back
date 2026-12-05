"""按页生成有界 PDF 预览，原件只留在当前解析进程的临时目录。"""

import os
import re
import subprocess
import sys
import tempfile
from collections.abc import Callable
from pathlib import Path
from time import monotonic

from engine_registry import MAX_FILE_BYTES, ParseCanceled, ParseError
from parser.v1 import parser_pb2 as pb

MAX_IMAGE_SIDE = 1800
MAX_IMAGE_BYTES = 12 << 20
_MAX_INFO_BYTES = 64 << 10
_PAGE_COUNT = re.compile(rb"^Pages:[ \t]+([0-9]{1,10})[ \t]*\r?$", re.MULTILINE)


def _run(
    argv: list[str], work: Path, active: Callable[[], bool], deadline: float,
    stdout: int = subprocess.DEVNULL,
) -> None:
    # 1. 子进程只使用固定参数和任务路径；丢弃可能含原件信息的错误输出。
    if not active():
        raise ParseCanceled()
    if sys.platform == "linux":
        # 1.1 容器内限制子进程地址空间、CPU 时间与生成文件大小。
        size_limit = MAX_IMAGE_BYTES if stdout == subprocess.DEVNULL else _MAX_INFO_BYTES
        argv = ["prlimit", "--as=805306368", "--cpu=15", f"--fsize={size_limit}", "--", *argv]
    with subprocess.Popen(
        argv, cwd=work, env={**os.environ, "LC_ALL": "C"}, stdin=subprocess.DEVNULL,
        stdout=stdout, stderr=subprocess.DEVNULL,
    ) as child:
        try:
            # 2. 轮询取消与剩余预算；超时或断开时结束并回收当前子进程。
            while active():
                remaining = deadline - monotonic()
                if remaining <= 0:
                    raise ParseError("PDF 预览执行超时")
                try:
                    if child.wait(timeout=min(remaining, 0.2)) != 0:
                        raise ParseError("PDF 无法读取或渲染")
                    if not active():
                        raise ParseCanceled()
                    return
                except subprocess.TimeoutExpired:
                    continue
            raise ParseCanceled()
        finally:
            if child.poll() is None:
                child.kill()
                child.wait()


def preview_pdf(path: Path, page: int, active: Callable[[], bool] = lambda: True) -> pb.PDFPreviewResponse:
    """输入受信临时原件路径和页号，返回实际页数及可选 PNG。"""
    if not 0 < path.stat().st_size <= MAX_FILE_BYTES:
        raise ParseError("PDF 大小超出预览限制")
    deadline = monotonic() + 15
    with tempfile.TemporaryDirectory(prefix="knowledge-pdf-page-") as directory:
        work = Path(directory)
        # 1. 从原件取得完整页数，避免根据 IR 页码漏掉空白尾页。
        with tempfile.TemporaryFile(dir=work) as info:
            _run(["pdfinfo", str(path.absolute())], work, active, deadline, info.fileno())
            info.seek(0)
            output = info.read(_MAX_INFO_BYTES + 1)
        matches = _PAGE_COUNT.findall(output)
        if len(output) > _MAX_INFO_BYTES or not matches or not 0 < int(matches[-1]) < 2**32:
            raise ParseError("PDF 页数无效")
        page_count = int(matches[-1])
        if page == 0 or page > page_count:
            return pb.PDFPreviewResponse(page_count=page_count)
        # 2. 只渲染请求的一页，限定最大边长、输出字节和累积运行时间。
        output_prefix = work / "page"
        _run(
            ["pdftoppm", "-f", str(page), "-l", str(page), "-scale-to", str(MAX_IMAGE_SIDE),
             "-singlefile", "-png", str(path.absolute()), str(output_prefix)],
            work, active, deadline,
        )
        with output_prefix.with_suffix(".png").open("rb") as image:
            png = image.read(MAX_IMAGE_BYTES + 1)
        if not png.startswith(b"\x89PNG\r\n\x1a\n") or len(png) > MAX_IMAGE_BYTES:
            raise ParseError("PDF 页图超出预览限制")
        return pb.PDFPreviewResponse(page_count=page_count, png=png)


def preview_pdf_bytes(raw: bytes, page: int, active: Callable[[], bool]) -> pb.PDFPreviewResponse:
    """将 gRPC 请求的 PDF 字节置于独立临时目录，再执行共享的预览入口。"""
    if not 0 < len(raw) <= MAX_FILE_BYTES:
        raise ParseError("PDF 大小超出预览限制")
    if not active():
        raise ParseCanceled()
    with tempfile.TemporaryDirectory(prefix="knowledge-pdf-input-") as directory:
        path = Path(directory) / "input.pdf"
        path.write_bytes(raw)
        return preview_pdf(path, page, active)
