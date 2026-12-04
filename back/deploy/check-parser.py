"""Docker 探针：使用内部令牌检查解析器注册状态，不上传文件。"""

import os

import grpc

from parser.v1 import parser_pb2 as pb
from parser.v1 import parser_pb2_grpc


def main() -> int:
    """配置缺失或 Status 未就绪则返回非零；不输出地址、凭证或响应。"""
    # 1. 读取与 Python 解析服务共享的内部连接配置。
    address = os.environ.get("KNOWLEDGE_PARSER_ADDR", "")
    token = os.environ.get("KNOWLEDGE_PARSER_TOKEN", "")
    if not address or not token:
        return 1

    # 2. 用比 Compose 探针更短的 deadline 读取就绪标志。
    try:
        with grpc.insecure_channel(address) as channel:
            status = parser_pb2_grpc.ParserStub(channel).Status(
                pb.StatusRequest(), timeout=2, metadata=(("authorization", f"Bearer {token}"),)
            )
        return 0 if status.ready and status.engines else 1
    except grpc.RpcError:
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
