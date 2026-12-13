#!/usr/bin/env python3
"""Check that the Redis ACL permits loading existing login counters from AOF."""
import base64
from pathlib import Path
import subprocess
import sys
import time
import uuid

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "tests"))
from client import Client, Failure, arguments, check, run


def main():
    args = arguments("Verify login counters survive an explicit Redis restart",
                     lambda parser: parser.add_argument("--restart-redis", action="store_true"))
    check(args.restart_redis, "pass --restart-redis on a dedicated test stand")
    client = Client(args.base_url, args.ca_file, timeout=4)
    name = "u_aof_" + uuid.uuid4().hex[:12]
    credential = base64.b64encode((name + ":T3st-" + uuid.uuid4().hex).encode()).decode()
    headers = {"Authorization": "Basic " + credential}
    for _ in range(2):
        client.call("POST", "/api/v1/auth/sessions", 401, headers=headers)

    subprocess.run(["docker", "compose", "restart", "redis"], check=True, stdout=subprocess.DEVNULL)
    deadline = time.monotonic() + 30
    while True:
        try:
            client.call("GET", "/health/ready", schema="Health")
            break
        except Failure:
            check(time.monotonic() < deadline, "API did not recover after Redis restart")
            time.sleep(0.5)

    response = client.call("POST", "/api/v1/auth/sessions", 429, headers=headers)
    check(int(response["headers"].get("Retry-After", "0")) > 0, "missing Retry-After after Redis restart")
    print("PASS: login counter survived Redis restart and the third login returned 429")


if __name__ == "__main__":
    run(main)
