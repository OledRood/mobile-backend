#!/bin/sh
set -eu
umask 077
cd "$(dirname "$0")/../../.."

tls=secrets/backend-tls
peer=$(docker compose ps -q s3)
test -n "$peer" || { echo 'Start the disposable Compose stand before rotating its leaf.' >&2; exit 1; }
image_id() {
    docker inspect -f '{{.Image}}' "$(docker compose ps -q "$1")"
}
worker_container=$(docker compose ps -q worker)
worker_image=$(image_id worker)
proxy_image=$(image_id otel-metrics)
fixtures=$(mktemp -d)
trap 'rm -rf "$fixtures"' EXIT
trap 'exit 1' HUP INT TERM
cp "$tls/ca/ca.crt" "$fixtures/backend-ca.crt"
cp "$tls/otel-client-worker/client.pem" "$fixtures/old.pem"

sh scripts/init-backend-tls.sh --rotate otel-worker > "$fixtures/issuance.log" 2>&1 || {
    echo 'OTLP worker leaf issuance failed' >&2
    exit 1
}
cp "$tls/otel-client-worker/client.pem" "$fixtures/new.pem"
test "$(openssl x509 -in "$fixtures/old.pem" -noout -serial)" != \
    "$(openssl x509 -in "$fixtures/new.pem" -noout -serial)"
test "$(docker compose ps -q worker)" = "$worker_container"
test "$(image_id worker)" = "$worker_image"
test "$(image_id otel-metrics)" = "$proxy_image"

docker run --rm -i --network "container:$peer" -v "$fixtures:/fixtures:ro" \
    "${OTEL_MTLS_PROBE_IMAGE:-python:3.12-alpine}" python - <<'PY'
import ssl
import urllib.error
import urllib.request

for name, expected in (("new", 200), ("old", 403)):
    ctx = ssl.create_default_context(cafile="/fixtures/backend-ca.crt")
    ctx.load_cert_chain(f"/fixtures/{name}.pem")
    request = urllib.request.Request(
        "https://otel-collector:4318/v1/traces", data=b"{}",
        headers={"Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(request, context=ctx, timeout=5) as response:
            status = response.status
    except urllib.error.HTTPError as error:
        status = error.code
        error.close()
    assert status == expected, f"{name} worker leaf got HTTP {status}, expected {expected}"
print("PASS: new worker leaf is accepted, previously trusted leaf receives 403 on a fresh connection")
PY
