#!/usr/bin/env python3
"""Exercise the JSON body limit through all three public write routes."""
import json
from pathlib import Path
import sys
import uuid

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "tests"))
from client import Client, arguments, check, run


MAX_JSON_BYTES = 64 * 1024


def within_limit(value):
    encoded = json.dumps(value, ensure_ascii=False).encode()
    return encoded.ljust(MAX_JSON_BYTES, b" ")


def check_limit(client, path, body, schema, actor=None, headers=None, chunked=False):
    request_headers = {"Content-Type": "application/json", **(headers or {})}
    boundary = within_limit(body)
    oversized = (boundary, b" ") if chunked else boundary + b" "
    rejected = client.call("POST", path, 413, actor=actor, raw=oversized, headers=request_headers)
    check(rejected["json"]["error"]["code"] == "payload_too_large", "wrong size-limit error")
    accepted = client.call("POST", path, 201, actor=actor, raw=boundary, headers=request_headers, schema=schema)
    return accepted["json"]


def main():
    args = arguments("Verify the 64 KiB JSON limit on the public API")
    client = Client(args.base_url, args.ca_file)
    check_limit(client, "/api/v1/users", {
        "username": "u_json_" + uuid.uuid4().hex[:12],
        "display_name": "Проверка лимита",
        "password": "T3st-" + uuid.uuid4().hex,
    }, "User")
    actor = client.user("bodylimit")
    chat = check_limit(client, "/api/v1/chats", {
        "title": "Проверка лимита",
        "member_ids": [actor["id"]],
    }, "Chat", actor=actor)
    check_limit(client, "/api/v1/chats/" + chat["id"] + "/messages", {
        "text": "Проверка лимита",
    }, "Message", actor=actor, headers={"Idempotency-Key": uuid.uuid4().hex}, chunked=True)
    print("PASS: registration, chat and message accept 65536 bytes and reject 65537 with 413; includes chunked transfer")


if __name__ == "__main__":
    run(main)
