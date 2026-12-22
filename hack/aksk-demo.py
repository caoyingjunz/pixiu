#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""Pixiu AK/SK 签名调用演示脚本（仅用 Python 3 标准库，无第三方依赖）。

用途
----
用于联调 pixiu 新增的 AK/SK（AccessKey/SecretKey）签名认证，签名算法与服务端
pkg/util/accesssign 完全一致：对 canonical request 做 HMAC-SHA256，输出小写 hex。

环境变量
--------
  PIXIU_BASE        服务地址，默认 http://127.0.0.1:8091
  PIXIU_ACCESS_KEY  AK（必填）
  PIXIU_SECRET_KEY  SK（必填）

用量示例
--------
  # 默认示例：GET /pixiu/clusters（root 可直接访问）
  PIXIU_ACCESS_KEY=xxx PIXIU_SECRET_KEY=yyy python3 hack/aksk-demo.py

  # 带 query 的 GET（query 与 path 拼在一起即可）
  PIXIU_ACCESS_KEY=xxx PIXIU_SECRET_KEY=yyy \\
      python3 hack/aksk-demo.py GET '/pixiu/users?page=1&limit=10'

  # 带 JSON 体的 POST
  PIXIU_ACCESS_KEY=xxx PIXIU_SECRET_KEY=yyy \\
      python3 hack/aksk-demo.py POST '/pixiu/clusters' '{"name":"demo"}'

  # 只算签名不发请求，打印中间量用于和服务端对照
  PIXIU_ACCESS_KEY=xxx PIXIU_SECRET_KEY=yyy \\
      python3 hack/aksk-demo.py GET '/pixiu/clusters' --sign-only

注意事项
--------
  1. X-Pixiu-Content-SHA256 必须携带：请求体的 sha256 小写 hex；无请求体时
     使用空串哈希 e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855。
  2. 大请求（>1MiB）服务端不校验体摘要，可固定填字面量 UNSIGNED-PAYLOAD。
  3. nonce 长度 8-64，仅允许 [A-Za-z0-9_-]；timestamp 为 Unix 秒，需在时间窗内。
  4. 认证失败时 HTTP 状态码仍可能返回 200，务必读取响应体的 code 字段判断 biz 结果。
  5. 服务端路径黑名单：/pixiu/api-keys 前缀与 /pixiu/auth/ 前缀会返回 403，
     不要用它们做示例（AK 不能管理凭据、不能登录/登出）。
"""

from __future__ import annotations

import hashlib
import hmac
import json
import os
import secrets
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

DEFAULT_BASE = "http://127.0.0.1:8091"
EMPTY_SHA256 = hashlib.sha256(b"").hexdigest()

# RFC3986 未保留字符：A-Za-z0-9-._~。urllib.parse.quote 默认保留 '/'，
# 这里显式把 safe 收窄到 "-._~"，使其与 Go url.QueryEscape 的去留一致
# （字母/数字/'.'/'-'/'_'/'~' 不编码，其余百分号大写，空格 -> %20）。
_QUERY_SAFE = "-._~"


def _escape_component(s: str) -> str:
    """按 RFC3986 编码单个 query 组件（空格编码为 %20，不是 +）。"""
    return urllib.parse.quote(s, safe=_QUERY_SAFE)


def canonical_query(query: str) -> str:
    """将 query 字符串规范化：key 升序、同 key 的 value 升序，
    每项 encode(k)=encode(v)，空值保留 "k="，以 "&" 连接。
    """
    if not query:
        return ""
    # parse_qsl 会同时解码 %XX 与 '+'（'+' 视为空格），与服务端 url.ParseQuery 行为一致；
    # keep_blank_values=True 保留 "k=" 这类空值项。
    pairs = urllib.parse.parse_qsl(query, keep_blank_values=True)
    # 按 (key, value) 元组排序等价于「key 升序 + 同 key 的 value 升序」。
    pairs.sort(key=lambda kv: (kv[0], kv[1]))
    return "&".join(
        "%s=%s" % (_escape_component(k), _escape_component(v)) for k, v in pairs
    )


def sign(secret_key: str, canonical: str) -> str:
    """以 SecretKey 对 canonical 计算 HMAC-SHA256，返回小写 hex。"""
    return hmac.new(
        secret_key.encode("utf-8"), canonical.encode("utf-8"), hashlib.sha256
    ).hexdigest()


def build_request(
    method: str,
    raw_path: str,
    body: bytes | None = None,
    access_key: str = "",
    secret_key: str = "",
    timestamp: str | None = None,
    nonce: str | None = None,
    unsigned_payload: bool = False,
):
    """构造签名请求。

    返回 dict：request_path（相对路径，含规范化后的 query）、headers、
    canonical、signature、content_sha256、timestamp、nonce。
    """
    split = urllib.parse.urlsplit(raw_path)
    escaped_path = urllib.parse.quote(split.path or "/", safe="/")
    cq = canonical_query(split.query)

    if unsigned_payload:
        content_sha256 = "UNSIGNED-PAYLOAD"
    else:
        content_sha256 = hashlib.sha256(body or b"").hexdigest()

    if timestamp is None:
        timestamp = str(int(time.time()))
    if nonce is None:
        # token_urlsafe 的字符集恰为 [A-Za-z0-9_-]，长度 22 符合 8-64 要求。
        nonce = secrets.token_urlsafe(16)

    # canonical 6 行以 "\n" 连接，末尾不加换行。
    canonical = "\n".join(
        [method.upper(), escaped_path, cq, content_sha256, timestamp, nonce]
    )
    signature = sign(secret_key, canonical)

    headers = {
        "X-Pixiu-Access-Key": access_key,
        "X-Pixiu-Timestamp": timestamp,
        "X-Pixiu-Nonce": nonce,
        "X-Pixiu-Content-SHA256": content_sha256,
        "X-Pixiu-Signature": signature,
    }
    if body is not None:
        headers["Content-Type"] = "application/json"

    request_path = escaped_path + (("?" + cq) if cq else "")
    return {
        "request_path": request_path,
        "headers": headers,
        "canonical": canonical,
        "signature": signature,
        "content_sha256": content_sha256,
        "timestamp": timestamp,
        "nonce": nonce,
    }


def _pretty_print_response(status: int, raw: bytes) -> None:
    print("HTTP status: %d" % status)
    text = raw.decode("utf-8", errors="replace")
    try:
        obj = json.loads(text)
    except ValueError:
        print(text)
        return
    print(json.dumps(obj, ensure_ascii=False, indent=2))


def main(argv: list[str]) -> int:
    method = "GET"
    raw_path = "/pixiu/clusters"
    body_arg = None
    sign_only = False

    positionals = []
    for arg in argv:
        if arg == "--sign-only":
            sign_only = True
        else:
            positionals.append(arg)
    if len(positionals) >= 1:
        method = positionals[0]
    if len(positionals) >= 2:
        raw_path = positionals[1]
    if len(positionals) >= 3:
        body_arg = positionals[2]
    if len(positionals) > 3:
        print("用法: python3 hack/aksk-demo.py <METHOD> <PATH[?query]> "
              "[JSON_BODY] [--sign-only]", file=sys.stderr)
        return 2

    access_key = os.environ.get("PIXIU_ACCESS_KEY", "").strip()
    secret_key = os.environ.get("PIXIU_SECRET_KEY", "").strip()
    if not access_key or not secret_key:
        print("错误: 必须设置环境变量 PIXIU_ACCESS_KEY 与 PIXIU_SECRET_KEY",
              file=sys.stderr)
        return 2

    base = os.environ.get("PIXIU_BASE", DEFAULT_BASE).rstrip("/")
    body = body_arg.encode("utf-8") if body_arg is not None else None

    req = build_request(
        method=method,
        raw_path=raw_path,
        body=body,
        access_key=access_key,
        secret_key=secret_key,
    )

    full_url = base + req["request_path"]

    if sign_only:
        print("method:          %s" % method.upper())
        print("url:             %s" % full_url)
        print("timestamp:       %s" % req["timestamp"])
        print("nonce:           %s" % req["nonce"])
        print("content-sha256:  %s" % req["content_sha256"])
        print("signature:       %s" % req["signature"])
        print("canonical:")
        print(req["canonical"])
        print("canonical(repr): %r" % req["canonical"])
        return 0

    request = urllib.request.Request(
        full_url, data=body, method=method.upper(), headers=req["headers"]
    )
    print("request: %s %s" % (method.upper(), full_url))
    try:
        with urllib.request.urlopen(request, timeout=30) as resp:
            _pretty_print_response(resp.status, resp.read())
            return 0
    except urllib.error.HTTPError as e:
        # 服务端认证失败可能带非 2xx，也可能是 HTTP 200 + 响应体 code 字段。
        _pretty_print_response(e.code, e.read())
        return 1
    except urllib.error.URLError as e:
        print("请求失败: %s" % e.reason, file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
