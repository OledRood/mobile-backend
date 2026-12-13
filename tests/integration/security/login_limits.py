#!/usr/bin/env python3
"""Bounded login protection checks for a dedicated Lab 7 stand."""

import argparse
import base64
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timezone
from email.utils import parsedate_to_datetime
from pathlib import Path
import sys
from threading import Barrier
import uuid

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "tests"))
from client import Client, check, run  # noqa: E402

LOGIN = "/api/v1/auth/sessions"
WRONG_PASSWORD = "synthetic-wrong-password"


def username():
    return "limit_" + uuid.uuid4().hex[:20]


def registered_username(client):
    name = username()
    client.call("POST", "/api/v1/users", 201, schema="User", body={
        "username": name,
        "password": "synthetic-" + uuid.uuid4().hex,
        "display_name": "Login limits fixture",
    })
    return name


def login(client, name, expected, headers=None):
    credential = base64.b64encode(f"{name}:{WRONG_PASSWORD}".encode()).decode()
    return client.call("POST", LOGIN, expected, headers={
        **(headers or {}), "Authorization": "Basic " + credential,
    })


def check_rate_limit(response):
    check(response["json"]["error"]["code"] == "rate_limited", "incorrect rate-limit error code")
    delay = response["headers"].get("Retry-After", "")
    if delay.isascii() and delay.isdecimal():
        check(int(delay) > 0, "Retry-After must be greater than zero")
        return
    try:
        retry_at = parsedate_to_datetime(delay)
    except ValueError:
        retry_at = None
    check(retry_at is not None and retry_at.tzinfo is not None and
          retry_at > datetime.now(timezone.utc), "expected a valid future Retry-After")


def replicas(client):
    name = registered_username(client)
    instances = {login(client, name, 401)["headers"]["X-Instance-Id"] for _ in range(2)}
    check(len(instances) == 2, "setup did not route the first two requests to different replicas")
    check_rate_limit(login(client, name, 429))


def one_ip(client):
    for _ in range(2):
        login(client, username(), 401)
    check_rate_limit(login(client, username(), 429))


def one_login(client_a, client_b):
    name = registered_username(client_a)
    for _ in range(2):
        login(client_a, name, 401)
    # A has exhausted its IP budget. B still has room for a different login.
    login(client_b, username(), 401)
    check_rate_limit(login(client_b, name, 429))


def forwarded_headers(client):
    for _ in range(2):
        login(client, username(), 401)
    for i, header in enumerate(("X-Forwarded-For", "Forwarded", "X-Real-IP", "X-Client-IP"), 1):
        address = f"192.0.2.{i}"
        supplied = "for=" + address if header == "Forwarded" else address
        check_rate_limit(login(client, username(), 429, {header: supplied}))


def concurrent_requests(client_factory, name, expected):
    # Each worker gets its own opener and client connection.
    count = 6
    gate = Barrier(count, timeout=10)

    def attempt(_):
        worker = client_factory()
        gate.wait()
        return login(worker, name, expected)

    with ThreadPoolExecutor(max_workers=count) as workers:
        return list(workers.map(attempt, range(count)))


def atomic_rate_limit(client_factory):
    # Unknown synthetic user keeps Argon2 slots out of the measured path.
    responses = concurrent_requests(client_factory, username(), (401, 429))
    instances = {response["headers"]["X-Instance-Id"] for response in responses}
    check(len(instances) == 2, "setup did not reach both API replicas")
    check(sum(response["status"] == 401 for response in responses) == 2,
          "concurrent attempts did not consume exactly the two shared permits")
    for response in responses:
        if response["status"] == 429:
            check_rate_limit(response)


def argon_slots(client_factory):
    client = client_factory()
    responses = concurrent_requests(client_factory, registered_username(client), (401, 429))
    instances = {response["headers"]["X-Instance-Id"] for response in responses}
    check(len(instances) == 1, "setup must route the whole burst to a single API replica")
    statuses = {response["status"] for response in responses}
    check(statuses == {401, 429},
          "expected some requests to verify and excess concurrent requests to be rejected")
    for response in responses:
        if response["status"] == 429:
            check_rate_limit(response)
            check(response["headers"].get("Retry-After") == "1",
                  "an occupied Argon2id slot must return Retry-After: 1")


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("case", choices=("replicas", "ip", "login", "headers", "atomic", "argon"))
    cli.add_argument("--base-url", required=True)
    cli.add_argument("--ca-file")
    cli.add_argument("--second-base-url", help="same stand, reachable from a distinct observed client IP")
    args = cli.parse_args()

    def client_factory():
        return Client(args.base_url, args.ca_file)

    client = client_factory()
    if args.case == "login":
        if not args.second_base_url:
            cli.error("login case needs --second-base-url through a different network source")
        one_login(client, Client(args.second_base_url, args.ca_file))
    elif args.case == "atomic":
        atomic_rate_limit(client_factory)
    elif args.case == "argon":
        argon_slots(client_factory)
    else:
        {"replicas": replicas, "ip": one_ip, "headers": forwarded_headers}[args.case](client)
    print("PASS:", args.case)


if __name__ == "__main__":
    run(main)
