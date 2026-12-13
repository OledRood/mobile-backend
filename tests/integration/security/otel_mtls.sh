#!/bin/sh
set -eu
umask 077
cd "$(dirname "$0")/../../.."

tls=secrets/backend-tls
peer=$(docker compose ps -q s3)
test -n "$peer" || { echo 'Start the Compose stand before running the OTLP probe.' >&2; exit 1; }
fixtures=$(mktemp -d)
trap 'rm -rf "$fixtures"' EXIT
trap 'exit 1' HUP INT TERM
cp "$tls/ca/ca.crt" "$fixtures/backend-ca.crt"
for producer in api worker relay; do
    cp "$tls/otel-client-$producer/client.pem" "$fixtures/$producer.pem"
done

issue_test_client() {
    label=$1
    san=$2
    issuer=$3
    openssl req -new -newkey rsa:2048 -nodes -subj '/CN=otel-api' \
        -keyout "$fixtures/$label.key" -out "$fixtures/$label.csr" >/dev/null 2>&1
    printf '%s\n' 'basicConstraints=critical,CA:FALSE' 'keyUsage=critical,digitalSignature' \
        'extendedKeyUsage=clientAuth' "subjectAltName=DNS:$san" > "$fixtures/$label.ext"
    openssl x509 -req -days 1 -set_serial "0x$(openssl rand -hex 16)" \
        -in "$fixtures/$label.csr" -extfile "$fixtures/$label.ext" -CA "$issuer/ca.crt" -CAkey "$issuer/ca.key" \
        -out "$fixtures/$label.crt" >/dev/null 2>&1
    openssl verify -purpose sslclient -CAfile "$issuer/ca.crt" "$fixtures/$label.crt" >/dev/null
    cat "$fixtures/$label.crt" "$fixtures/$label.key" > "$fixtures/$label.pem"
}
issue_test_client wrong-san wrong-telemetry "$(python3 scripts/otel_pki.py signer-path)"
issue_test_client foreign otel-api "$tls/telemetry-client-ca"

marker=$(python3 -c 'import uuid; print("test-mtls-" + uuid.uuid4().hex)')
docker run --rm -i --network "container:$peer" -v "$fixtures:/fixtures:ro" \
    "${OTEL_MTLS_PROBE_IMAGE:-python:3.12-alpine}" python - "$marker" <<'PY'
import json
import socket
import ssl
import sys
import time
import urllib.error
import urllib.request


def ingest(role, signal="traces", body=None, headers=None, tls12=False):
    ctx = ssl.create_default_context(cafile="/fixtures/backend-ca.crt")
    if tls12:
        # TLS 1.2 reports a rejected client certificate before the first HTTP write.
        ctx.maximum_version = ssl.TLSVersion.TLSv1_2
    if role:
        ctx.load_cert_chain(f"/fixtures/{role}.pem")
    request = urllib.request.Request(
        f"https://otel-collector:4318/v1/{signal}",
        data=json.dumps(body or {}).encode(),
        headers={"Content-Type": "application/json", **(headers or {})},
    )
    with urllib.request.urlopen(request, context=ctx, timeout=5) as response:
        return response.status


for role in ("api", "worker", "relay"):
    assert ingest(role) == 200
print("PASS: OTLP accepts API, worker and relay identities")

for role in (None, "foreign"):
    try:
        ingest(role, tls12=True)
    except ssl.SSLError:
        pass
    except urllib.error.URLError as error:
        if not isinstance(error.reason, ssl.SSLError):
            raise
    else:
        raise AssertionError("OTLP accepted a missing or untrusted client certificate")
print("PASS: TLS rejects missing and foreign-CA client certificates")

try:
    ingest("wrong-san", headers={"X-OTLP-Service-Name": "messenger-api"})
except urllib.error.HTTPError as error:
    if error.code != 403:
        raise
    error.close()
else:
    raise AssertionError("OTLP accepted an unauthorized SAN from its own CA")
print("PASS: a valid certificate from the ingest CA with the wrong SAN receives 403")

try:
    with socket.create_connection(("otel-collector", 4319), timeout=2):
        raise AssertionError("private receiver reachable from Docker network")
except ConnectionRefusedError:
    pass
print("PASS: private OTLP receiver is reachable only over loopback")

body = {"resourceLogs": [{
    "resource": {"attributes": [{"key": "service.name", "value": {"stringValue": "messenger-api"}}]},
    "scopeLogs": [{"logRecords": [{
        "timeUnixNano": str(time.time_ns()), "body": {"stringValue": sys.argv[1]}, "severityText": "INFO",
    }]}],
}]}
assert ingest("worker", "logs", body, {"X-OTLP-Service-Name": "messenger-api"}) == 200
PY

python3 - "$marker" <<'PY'
import json
import os
from pathlib import Path
import ssl
import sys
import time
from urllib.parse import urlencode
import urllib.request

tls = Path("secrets/backend-tls")
ctx = ssl.create_default_context(cafile=str(tls / "ca/ca.crt"))
ctx.load_cert_chain(tls / "operator-observe/tls.crt", tls / "operator-observe/tls.key")
endpoint = "https://localhost:" + os.environ.get("LOKI_PORT", "3107") + "/loki/api/v1/query_range?"


def rows(role):
    query = '{service_name="messenger-' + role + '"} |= "' + sys.argv[1] + '"'
    with urllib.request.urlopen(endpoint + urlencode({"query": query}), context=ctx, timeout=4) as response:
        return json.load(response)["data"]["result"]


deadline = time.monotonic() + 30
while not rows("worker"):
    if time.monotonic() >= deadline:
        raise AssertionError("worker event did not arrive under certificate identity")
    time.sleep(0.5)
assert not rows("api"), "OTLP accepted a forged API service identity"
print("PASS: Loki identifies the sender by its certificate, ignoring the supplied header and service label")
PY
