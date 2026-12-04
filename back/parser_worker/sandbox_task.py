"""OpenSandbox 一次性解析入口；只读输入文件并把 IR Protobuf 写入输出文件。"""

import argparse
from pathlib import Path

from parsers import DEFAULT_REGISTRY


def main() -> int:
    """执行单次受限解析，使用退出码区分用户原件错误和服务异常。"""
    parser = argparse.ArgumentParser()
    parser.add_argument("--input", required=True)
    parser.add_argument("--filename", required=True)
    parser.add_argument("--output", required=True)
    args = parser.parse_args()

    raw = Path(args.input).read_bytes()
    try:
        response = DEFAULT_REGISTRY.parse(args.filename, raw)
    except (ValueError, UnicodeError):
        # 2. 原件格式、内容或解析预算错误由 Go 转成可展示的校验错误。
        return 2
    except Exception:
        # 3. 依赖或未知引擎异常不把异常原文带回 Go。
        return 3
    Path(args.output).write_bytes(response.SerializeToString())
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
