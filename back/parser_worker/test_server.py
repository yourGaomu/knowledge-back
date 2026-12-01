import unittest
from concurrent.futures import ThreadPoolExecutor

import grpc

from engine_registry import EngineSpec, ParseError, ParserRegistry
from parser.v1 import parser_pb2 as pb
from parser.v1 import parser_pb2_grpc
from server import ParserService


class ParserServiceTest(unittest.TestCase):
    def test_registry_is_used_only_after_auth_and_errors_are_safe(self) -> None:
        calls: list[bytes] = []

        def engine(raw: bytes):
            calls.append(raw)
            if raw == b"failure":
                raise RuntimeError("合成敏感异常详情")
            if raw == b"invalid":
                raise ParseError("合成敏感校验详情")
            yield pb.Block(text="合成解析结果")

        token = "t" * 32
        registry = ParserRegistry([EngineSpec("fixture_v1", 1, (".fixture",), lambda: engine)])
        with ThreadPoolExecutor(max_workers=2) as executor:
            service = grpc.server(executor)
            parser_pb2_grpc.add_ParserServicer_to_server(ParserService(token, registry), service)
            port = service.add_insecure_port("127.0.0.1:0")
            self.assertGreater(port, 0)
            service.start()
            try:
                with grpc.insecure_channel(f"127.0.0.1:{port}") as channel:
                    parser = parser_pb2_grpc.ParserStub(channel)
                    req = pb.ParseRequest(filename="source.fixture", content=b"hello")
                    auth = (("authorization", f"Bearer {token}"),)
                    with self.assertRaises(grpc.RpcError) as denied:
                        parser.Parse(req, timeout=2)
                    self.assertEqual(denied.exception.code(), grpc.StatusCode.UNAUTHENTICATED)
                    with self.assertRaises(grpc.RpcError) as denied_status:
                        parser.Status(pb.StatusRequest(), timeout=2)
                    self.assertEqual(denied_status.exception.code(), grpc.StatusCode.UNAUTHENTICATED)
                    self.assertEqual(calls, [])

                    self.assertEqual(parser.Parse(req, timeout=2, metadata=auth).blocks[0].text, "合成解析结果")
                    req.content = b"failure"
                    with self.assertRaises(grpc.RpcError) as failure:
                        parser.Parse(req, timeout=2, metadata=auth)
                    self.assertEqual(failure.exception.code(), grpc.StatusCode.INTERNAL)
                    self.assertEqual(failure.exception.details(), "解析引擎异常")
                    req.content = b"invalid"
                    with self.assertRaises(grpc.RpcError) as invalid:
                        parser.Parse(req, timeout=2, metadata=auth)
                    self.assertEqual(invalid.exception.code(), grpc.StatusCode.INVALID_ARGUMENT)
                    self.assertNotIn("合成敏感", invalid.exception.details())
                    status = parser.Status(pb.StatusRequest(), timeout=2, metadata=auth)
                    self.assertTrue(status.ready)
                    self.assertEqual(status.max_concurrent, 2)
                    engine, = status.engines
                    self.assertEqual((engine.engine_id, engine.ir_version, list(engine.extensions)), ("fixture_v1", 1, [".fixture"]))
                    self.assertEqual((engine.ok, engine.failed, engine.invalid), (1, 1, 1))
                    self.assertEqual(calls, [b"hello", b"failure", b"invalid"])
            finally:
                service.stop(grace=0).wait(timeout=2)
