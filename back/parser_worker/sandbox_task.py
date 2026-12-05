"""OpenSandbox 一次性解析入口；只读输入文件并把 IR Protobuf 写入输出文件。"""

import argparse
from pathlib import Path

from parsers import DEFAULT_REGISTRY
from pdf_preview import preview_pdf


def main() -> int:
    """执行单次受限解析，使用退出码区分用户原件错误和服务异常。"""
    parser = argparse.ArgumentParser()
    parser.add_argument("--input", required=True)
    parser.add_argument("--filename", required=True)
    parser.add_argument("--output", required=True)
    parser.add_argument("--preview-page", type=int)
    args = parser.parse_args()

    # 1. 保留解析入口，按显式页号选择共享的 PDF 派生页渲染。
    try:
        path = Path(args.input)
        if args.preview_page is None:
            response = DEFAULT_REGISTRY.parse(args.filename, path.read_bytes())
        else:
            if not 0 <= args.preview_page < 2**32:
                return 2
            response = preview_pdf(path, args.preview_page)
        Path(args.output).write_bytes(response.SerializeToString())
    except (ValueError, UnicodeError):
        # 2. 原件格式、内容或解析预算错误由 Go 转成可展示的校验错误。
        return 2
    except Exception:
        # 3. 依赖或未知引擎异常不把异常原文带回 Go。
        return 3
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
