#!/usr/bin/env python3
"""Check that synthetic credentials stay out of responses and diagnostics."""
import base64
import os
from pathlib import Path
import ssl
import subprocess
import sys
import time
import urllib.error
from urllib.parse import urlencode
import urllib.request
import uuid

sys.path.insert(0, str(Path(__file__).resolve().parents[3] / "tests"))
from client import Client, arguments, check, run


def main():
    args = arguments("Verify that diagnostics omit synthetic credentials")
    client = Client(args.base_url, args.ca_file)
    actor = client.user("nolog")
    registration = actor["registration"]
    basic = base64.b64encode((registration["username"] + ":" + registration["password"]).encode())
    markers = (registration["password"].encode(), basic, actor["token"].encode())
    trace = uuid.uuid4().hex
    client.call("GET", "/api/v1/users/me", actor=actor, schema="User",
                headers={"traceparent": f"00-{trace}-0123456789abcdef-01"})
    response = client.call("GET", "/api/v1/users/me?" + urlencode({"token": actor["token"]}), 401)
    error = response["bytes"] + str(response["headers"]).encode()
    check(all(value not in error for value in markers), "credential present in an error response")

    logs = subprocess.run(["docker", "compose", "logs", "--no-color", "lb", "api"],
                          check=True, stdout=subprocess.PIPE).stdout
    check(b"method=GET status=401" in logs, "the rejected request was not logged by HAProxy")
    check(all(value not in logs for value in markers), "credential present in container logs")

    directory = Path("secrets/backend-tls")
    context = ssl.create_default_context(cafile=str(directory / "ca/ca.crt"))
    context.load_cert_chain(directory / "operator-observe/tls.crt", directory / "operator-observe/tls.key")
    targets = [
        ("Loki", "https://localhost:" + os.environ.get("LOKI_PORT", "3107") +
         "/loki/api/v1/query_range?" + urlencode({"query": '{service_name="messenger-api"} |= "' + trace + '"'})),
        ("Tempo", "https://localhost:" + os.environ.get("TEMPO_PORT", "3207") + "/api/traces/" + trace),
    ]
    for name, url in targets:
        deadline = time.monotonic() + 30
        while True:
            try:
                with urllib.request.urlopen(url, context=context, timeout=4) as result:
                    data = result.read()
            except urllib.error.HTTPError as error:
                if error.code != 404:
                    raise
                error.close()
                data = b""
            if trace.encode() in data.lower() or (name == "Tempo" and data):
                check(all(value not in data for value in markers), f"credential present in {name}")
                break
            check(time.monotonic() < deadline, f"diagnostics did not arrive in {name}")
            time.sleep(0.5)
    print("PASS: synthetic credentials absent from the error response, HAProxy, API, Loki and Tempo")


if __name__ == "__main__":
    run(main)
