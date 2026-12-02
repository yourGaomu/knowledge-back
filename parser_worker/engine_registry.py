import re
from collections.abc import Callable, Iterable, Iterator
from dataclasses import dataclass
from pathlib import Path
from threading import Lock
from time import monotonic_ns
from types import MappingProxyType
from typing import Protocol

from parser.v1 import parser_pb2 as pb

_ENGINE_ID = re.compile(r"[a-z][a-z0-9_-]{0,47}")
_EXTENSION = re.compile(r"\.[a-z0-9]{1,12}")

MAX_FILE_BYTES = 128 << 20  # 与 Go 的协议和安全上限保持一致。
MAX_TEXT_BYTES = 2 << 20
MAX_RESULT_BYTES = 12 << 20
MAX_BLOCKS = 8000
MAX_CONCURRENT = 2


class ParseError(ValueError):
    """可安全返回给调用端的文档解析错误。"""


class ParseCanceled(Exception):
    """客户端取消或截止时间已过，不再消费 IR 块。"""


class ParserEngine(Protocol):
    def __call__(self, raw: bytes, /) -> Iterator[pb.Block]:
        """输入已限制大小的原件字节，返回按原件顺序排列的 IR 块。"""
        ...


@dataclass(frozen=True, slots=True)
class EngineSpec:
    engine_id: str  # Worker 镜像内固定的引擎标识。
    ir_version: int  # 引擎返回的 IR 契约版本。
    extensions: tuple[str, ...]  # 可由该引擎处理的小写文件后缀。
    factory: Callable[[], ParserEngine]  # 启动时构造可并行调用的引擎。


class ParserRegistry:
    """在启动期注册可信引擎；运行时基于后缀只选定一个引擎，不回退。"""

    def __init__(self, specs: Iterable[EngineSpec]) -> None:
        specs = tuple(specs)
        ids: set[str] = set()
        suffixes: set[str] = set()
        # 1. 先校验完整注册表，不启动冲突或 IR 不兼容的引擎。
        for spec in specs:
            if not _ENGINE_ID.fullmatch(spec.engine_id) or spec.engine_id in ids or spec.ir_version != 1:
                raise ValueError("解析引擎标识重复、无效或 IR 版本不受支持")
            if not spec.extensions:
                raise ValueError("解析引擎必须至少支持一个文件后缀")
            ids.add(spec.engine_id)
            for suffix in spec.extensions:
                if not _EXTENSION.fullmatch(suffix) or suffix in suffixes:
                    raise ValueError("解析引擎后缀重复或无效")
                suffixes.add(suffix)
        if not 1 <= len(specs) <= 128:
            raise ValueError("必须注册 1 至 128 个解析引擎")

        # 2. 构造一次，冻结路由；请求数据不能动态注册或导入 Python 模块。
        by_suffix: dict[str, tuple[str, ParserEngine]] = {}
        for spec in specs:
            engine = spec.factory()
            if not callable(engine):
                raise ValueError("解析引擎工厂未返回可调用实现")
            by_suffix.update(dict.fromkeys(spec.extensions, (spec.engine_id, engine)))
        self._by_suffix = MappingProxyType(by_suffix)
        self._specs = tuple(sorted(specs, key=lambda spec: spec.engine_id))
        self._lock = Lock()
        self._stats = {spec.engine_id: [0, 0, 0, 0, 0] for spec in specs}

    def status(self) -> pb.StatusResponse:
        """返回构造完成的引擎与累计计数，不显示请求、路径或异常。"""
        with self._lock:
            engines = []
            for spec in self._specs:
                ok, invalid, failed, canceled, nanos = self._stats[spec.engine_id]
                engines.append(pb.EngineStatus(engine_id=spec.engine_id, ir_version=spec.ir_version,
                                               extensions=spec.extensions, ok=ok, invalid=invalid,
                                               failed=failed, canceled=canceled, elapsed_ms=nanos // 1_000_000))
        return pb.StatusResponse(ready=True, engines=engines, max_concurrent=MAX_CONCURRENT,
                                 max_file_bytes=MAX_FILE_BYTES, max_result_bytes=MAX_RESULT_BYTES,
                                 max_blocks=MAX_BLOCKS, max_text_bytes=MAX_TEXT_BYTES)

    def parse(self, filename: str, raw: bytes, active: Callable[[], bool] = lambda: True) -> pb.ParseResponse:
        """按文件名后缀解析原件字节，返回有界的 IR；不接收路径或用户指定的引擎。"""
        # 1. 分发前限制文件大小，未知格式不交给任何引擎探测。
        bound = self._by_suffix.get(Path(filename).suffix.lower())
        if bound is None:
            raise ParseError("当前解析器未注册该文件格式")
        if not raw or len(raw) > MAX_FILE_BYTES:
            raise ParseError("文件为空或超出大小限制")

        # 2. 指标按注册标识记录，客户端取消后不输出剩余结果。
        engine_id, engine = bound
        started = monotonic_ns()
        outcome = 0
        try:
            return self._parse(engine, raw, active)
        except (ParseError, UnicodeError):
            outcome = 1
            raise
        except ParseCanceled:
            outcome = 3
            raise
        except Exception:
            outcome = 2
            raise
        finally:
            with self._lock:
                counters = self._stats[engine_id]
                counters[outcome] += 1
                counters[4] += monotonic_ns() - started

    @staticmethod
    def _parse(engine: ParserEngine, raw: bytes, active: Callable[[], bool]) -> pb.ParseResponse:
        # 1. 每个引擎均经过统一 IR 预算检查，不返回部分解析结果。
        if not active():
            raise ParseCanceled
        result = pb.ParseResponse()
        text_size, result_size = 0, 0
        blocks = engine(raw)
        try:
            for block in blocks:
                if not active():
                    raise ParseCanceled
                text_size += len(block.text.encode("utf-8"))
                result_size += block.ByteSize() + 6  # 预留协议标签和长度前缀。
                if text_size > MAX_TEXT_BYTES or result_size > MAX_RESULT_BYTES or len(result.blocks) >= MAX_BLOCKS:
                    raise ParseError("解析结果超出大小限制")
                result.blocks.append(block)
        finally:
            close = getattr(blocks, "close", None)
            if close is not None:
                close()
        if not active():
            raise ParseCanceled
        if not result.blocks:
            raise ParseError("未提取到文本，扫描版 PDF 需要 OCR")
        return result
