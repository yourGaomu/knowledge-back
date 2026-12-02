"""初始化隔离的本地 BM25 物理索引；不接受任意连接地址，也不覆写已有映射。"""

import json
import os
import re
from urllib.error import HTTPError, URLError
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request, build_opener


class NoRedirect(HTTPRedirectHandler):
    """本地初始化请求只能访问固定回环地址。"""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


OPENER = build_opener(ProxyHandler({}), NoRedirect())

# 与 Go BM25 发布端字段一致；动态字段关闭，防止错误写入改变映射。
MAPPING = {
    "dynamic": "strict",
    "properties": {
        "space_id": {"type": "keyword"},  # 空间隔离键。
        "kb_id": {"type": "keyword"},  # 知识库隔离键。
        "version_id": {"type": "keyword"},  # 文档版本和撤下过滤键。
        "text": {"type": "text", "analyzer": "cjk", "similarity": "BM25"},  # 中文召回正文。
        "chunk_revision": {"type": "integer"},  # 权威切片修订号。
        "visible_from": {"type": "long"},  # 含起点的可见发布序号。
        "visible_to": {"type": "long"},  # 不含终点的可见发布序号。
    },
}


def request(url: str, data: dict | None = None) -> dict:
    """读取固定索引接口，限制响应体与等待时间。"""
    body = None if data is None else json.dumps(data).encode()
    req = Request(url, data=body, method="GET" if body is None else "PUT",
                  headers={"Content-Type": "application/json"})
    with OPENER.open(req, timeout=12) as response:
        payload = response.read((128 << 10) + 1)
    if len(payload) > 128 << 10:
        raise ValueError("索引响应超限")
    return json.loads(payload)


def ensure_index(name: str) -> bool:
    """创建缺失的本地索引，并验证名字对应物理索引且字段匹配。"""
    url = f"http://127.0.0.1:9200/{name}"
    # 1. 只在未找到索引时创建，不自动改写或删除旧数据。
    try:
        found = request(url + "/_mapping")
    except HTTPError as exc:
        if exc.code != 404:
            raise
        created = request(url + "?timeout=10s", {
            "settings": {"number_of_shards": 1, "number_of_replicas": 0},  # 本地单节点拓扑。
            "mappings": MAPPING,
        })
        if not (created.get("acknowledged") and created.get("shards_acknowledged") and created.get("index") == name):
            return False
        found = request(url + "/_mapping")

    # 2. 拒绝别名、多个索引及不兼容映射，避免后端绑定错误目标。
    if set(found) != {name}:
        return False
    mapping = found[name]["mappings"]
    return mapping.get("dynamic") == "strict" and all(
        all(mapping.get("properties", {}).get(field, {}).get(key) == value for key, value in schema.items())
        for field, schema in MAPPING["properties"].items()
    )


def main() -> int:
    """只向运维输出安全的成功或失败提示，失败返回非零以阻止 Go 启动。"""
    name = os.environ.get("KNOWLEDGE_LOCAL_BM25_INDEX", "")
    if not re.fullmatch(r"bm25_chunks_[a-z0-9_]{1,96}", name) or name.startswith("bm25_chunks_eval_"):
        print("本地 BM25 物理索引名称无效")
        return 1
    try:
        if ensure_index(name):
            print("本地 BM25 物理索引已就绪")
            return 0
    except (URLError, OSError, ValueError, KeyError, TypeError, AttributeError):
        pass
    print("本地 BM25 初始化失败或映射不兼容；未覆盖已有索引")
    return 1


if __name__ == "__main__":
    raise SystemExit(main())
