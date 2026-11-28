"""Run against an isolated developer instance with the parser and queue worker running."""
import json
import os
import time
import urllib.error
import urllib.request
import uuid


origin = os.environ.get("KNOWLEDGE_SMOKE_ORIGIN", "http://127.0.0.1:8091")
token = os.environ["KNOWLEDGE_TEST_TOKEN"]


def request(path, method="GET", data=None, content_type=None, authenticated=True):
    headers = {}
    if authenticated:
        headers["Authorization"] = "Bearer " + token
    if content_type:
        headers["Content-Type"] = content_type
    req = urllib.request.Request(origin + path, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=10) as response:
            return response.status, json.load(response)
    except urllib.error.HTTPError as exc:
        return exc.code, json.load(exc)


def upload(content, document=None):
    boundary = uuid.uuid4().hex
    body = (
        f"--{boundary}\r\n"
        'Content-Disposition: form-data; name="file"; filename="test.md"\r\n'
        "Content-Type: application/octet-stream\r\n\r\n"
    ).encode() + content + f"\r\n--{boundary}--\r\n".encode()
    path = "/v1/documents" if document is None else f"/v1/documents/{document}/versions"
    code, version = request(path, "POST", body, f"multipart/form-data; boundary={boundary}")
    assert code == 202, (code, version)
    return version


def wait_version(version_id, state, attempt=1):
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        code, preview = request(f"/v1/versions/{version_id}")
        assert code == 200, (code, preview)
        version = preview["version"]
        if version["attempt"] == attempt and version["status"] == state:
            return preview
        if version["attempt"] == attempt and version["status"] in ("prepared", "failed"):
            raise AssertionError(version)
        time.sleep(0.25)
    raise TimeoutError(f"version did not reach {state}: {preview['version']}")


def main():
    assert request("/v1/versions", authenticated=False)[0] == 401
    one = upload("# 手册\n第一版\n".encode())
    previous = wait_version(one["id"], "prepared")
    assert previous["chunks"][0]["text"] == "# 手册\n第一版"
    assert previous["chunks"][0]["source"] == {"heading": "手册", "heading_path": ["手册"], "line": 1}
    two = upload("# 手册\n第二版\n".encode(), one["document_id"])
    assert one["id"] != two["id"] and one["document_id"] == two["document_id"]
    assert (one["version"], two["version"]) == (1, 2)
    assert wait_version(two["id"], "prepared")["chunks"][0]["text"] == "# 手册\n第二版"
    assert wait_version(one["id"], "prepared")["chunks"][0]["text"] == "# 手册\n第一版"
    failed = upload(b"\xff\xfe\xff")
    assert "UTF-8" in wait_version(failed["id"], "failed")["version"]["error"]
    assert request(f"/v1/versions/{one['id']}/retry", "POST")[0] == 409
    assert request(f"/v1/versions/{failed['id']}/retry", "POST")[0] == 202
    wait_version(failed["id"], "failed", attempt=2)
    print("Smoke test passed: authorization, upload, immutable originals, source preview, versioning and retry")


if __name__ == "__main__":
    main()
