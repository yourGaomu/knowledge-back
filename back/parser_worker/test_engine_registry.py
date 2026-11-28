import unittest

from engine_registry import MAX_TEXT_BYTES, EngineSpec, ParseCanceled, ParseError, ParserRegistry
from parser.v1 import parser_pb2 as pb


class ParserRegistryTest(unittest.TestCase):
    def test_selects_only_one_factory_and_never_falls_back(self) -> None:
        calls = []

        def build():
            calls.append("build")

            def parse(raw: bytes):
                calls.append("parse")
                if raw == b"bad":
                    raise ParseError("合成解析失败")
                yield pb.Block(text=raw.decode())

            return parse

        reg = ParserRegistry([EngineSpec("example", 1, (".test", ".example"), build)])
        self.assertEqual(reg.parse("A.TEST", b"hello").blocks[0].text, "hello")
        with self.assertRaisesRegex(ParseError, "未注册"):
            reg.parse("A.unknown", b"hello")
        with self.assertRaisesRegex(ParseError, "合成解析失败"):
            reg.parse("B.example", b"bad")
        self.assertEqual(calls, ["build", "parse", "parse"])

    def test_invalid_registry_never_starts_an_engine(self) -> None:
        def no_build():
            self.fail("注册无效时不应构造任何引擎")

        valid = EngineSpec("first", 1, (".ext",), no_build)
        for bad in (
            valid,
            EngineSpec("next", 1, (".ext",), no_build),
            EngineSpec("next", 2, (".next",), no_build),
            EngineSpec("next", 1, (".next", ".next"), no_build),
        ):
            with self.subTest(spec=bad), self.assertRaises(ValueError):
                ParserRegistry([valid, bad])

    def test_budget_applies_to_registered_engines_and_closes_iterator(self) -> None:
        closed = []

        def oversized(_: bytes):
            try:
                yield pb.Block(text="a" * (MAX_TEXT_BYTES + 1))
                self.fail("预算超限后不应继续拉取 IR 块")
            finally:
                closed.append(True)

        reg = ParserRegistry([EngineSpec("large", 1, (".ext",), lambda: oversized)])
        with self.assertRaisesRegex(ParseError, "解析结果超出"):
            reg.parse("sample.ext", b"example")
        self.assertEqual(closed, [True])

    def test_cancel_stops_consuming_and_records_counter(self) -> None:
        closed = []
        active = True

        def interrupted(_: bytes):
            nonlocal active
            try:
                active = False
                yield pb.Block(text="不应返回的结果")
                self.fail("取消后不应继续提取下一个 IR 块")
            finally:
                closed.append(True)

        reg = ParserRegistry([EngineSpec("fixture", 1, (".ext",), lambda: interrupted)])
        with self.assertRaises(ParseCanceled):
            reg.parse("sample.ext", b"example", lambda: active)
        self.assertEqual(closed, [True])
        self.assertEqual((reg.status().engines[0].ok, reg.status().engines[0].canceled), (0, 1))
