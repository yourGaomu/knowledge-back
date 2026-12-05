import hmac
import ipaddress
import os
from concurrent import futures

import grpc

from engine_registry import MAX_CONCURRENT, MAX_FILE_BYTES, ParseCanceled, ParseError, ParserRegistry
from parser.v1 import parser_pb2_grpc
from parser.v1 import parser_pb2 as pb
from parsers import DEFAULT_REGISTRY
from pdf_preview import preview_pdf_bytes


class ParserService(parser_pb2_grpc.ParserServicer):
    def __init__(self, token: str, registry: ParserRegistry) -> None:
        self.token = token.encode()
        self.registry = registry

    def _authorize(self, context: grpc.ServicerContext) -> None:
        values = [value for key, value in context.invocation_metadata() if key == "authorization"]
        if len(values) != 1 or not hmac.compare_digest(values[0].encode(), b"Bearer " + self.token):
            context.abort(grpc.StatusCode.UNAUTHENTICATED, "解析服务凭证无效")

    def Status(self, request: pb.StatusRequest, context: grpc.ServicerContext) -> pb.StatusResponse:
        """校验内部令牌并返回引擎构造状态，不运行解析。"""
        self._authorize(context)
        return self.registry.status()

    def Parse(self, request: pb.ParseRequest, context: grpc.ServicerContext) -> pb.ParseResponse:
        """校验解析令牌，使用启动期注册的引擎解析请求文件并返回 IR。"""
        # 1. 仅授权的 Go 调用可进入解析器。
        self._authorize(context)
        # 2. 仅返回安全分类；由 Go 调用方关联任务并交给统一日志工厂。
        try:
            return self.registry.parse(request.filename, request.content, context.is_active)
        except ParseCanceled:
            context.abort(grpc.StatusCode.CANCELLED, "解析请求已取消")
        except ParseError:
            context.abort(grpc.StatusCode.INVALID_ARGUMENT, "原件格式、内容或解析预算不符合要求")
        except UnicodeError:
            context.abort(grpc.StatusCode.INVALID_ARGUMENT, "文本必须使用 UTF-8 编码")
        except Exception:
            context.abort(grpc.StatusCode.INTERNAL, "解析引擎异常")

    def PreviewPDF(self, request: pb.PDFPreviewRequest, context: grpc.ServicerContext) -> pb.PDFPreviewResponse:
        """校验内部凭证，按 PDF 字节和页号查询总页数或生成单页 PNG。"""
        # 1. 通过与解析请求相同的令牌校验后才能启动渲染。
        self._authorize(context)
        # 2. 将取消、原件错误和后端依赖错误映射为脱敏状态。
        try:
            return preview_pdf_bytes(request.content, request.page, context.is_active)
        except ParseCanceled:
            context.abort(grpc.StatusCode.CANCELLED, "PDF 预览请求已取消")
        except ParseError:
            context.abort(grpc.StatusCode.INVALID_ARGUMENT, "PDF 内容或预览预算不符合要求")
        except Exception:
            context.abort(grpc.StatusCode.INTERNAL, "PDF 渲染引擎异常")


def serve(registry: ParserRegistry = DEFAULT_REGISTRY) -> None:
    """启动内部 gRPC；定制 Worker 镜像只能在这里注入可信引擎注册表。"""
    token = os.environ.get("KNOWLEDGE_PARSER_TOKEN", "")
    if not 32 <= len(token) <= 256 or not token.isascii() or not token.isalnum():
        raise SystemExit("KNOWLEDGE_PARSER_TOKEN 必须为 32 至 256 个 ASCII 字母或数字")
    address = os.environ.get("KNOWLEDGE_PARSER_ADDR", "127.0.0.1:50051")
    host, _, _ = address.rpartition(":")
    try:
        if not ipaddress.ip_address(host.strip("[]")).is_loopback:
            raise ValueError
    except ValueError:
        raise SystemExit("当前解析服务仅允许监听回环地址") from None
    server = grpc.server(
        futures.ThreadPoolExecutor(max_workers=MAX_CONCURRENT),
        maximum_concurrent_rpcs=MAX_CONCURRENT,
        options=[("grpc.max_receive_message_length", MAX_FILE_BYTES + 4096)],
    )
    parser_pb2_grpc.add_ParserServicer_to_server(ParserService(token, registry), server)
    server.add_insecure_port(address)
    server.start()
    server.wait_for_termination()


if __name__ == "__main__":
    serve()
