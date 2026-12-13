#!/bin/sh
set -eu
umask 077
cd "$(dirname "$0")/../../.."

tls=secrets/backend-tls
peer=$(docker compose ps -q otel-collector)
test -n "$peer" || { echo 'Start the Compose stand before running the TLS probe.' >&2; exit 1; }
fixtures=$(mktemp -d)
trap 'rm -rf "$fixtures"' EXIT
trap 'exit 1' HUP INT TERM
cp "$tls/ca/ca.crt" "$fixtures/backend-ca.crt"
cp secrets/ingress-tls/ca/ca.crt "$fixtures/foreign-ca.crt"
for identity in collector-export grafana-query operator-observe; do
    cat "$tls/$identity/tls.crt" "$tls/$identity/tls.key" > "$fixtures/$identity.pem"
done
cp "$tls/otel-client-worker/client.pem" "$fixtures/otel-worker.pem"

docker run --rm -i --network "container:$peer" -v "$fixtures:/fixtures:ro" \
    "${OTEL_MTLS_PROBE_IMAGE:-python:3.12-alpine}" python - <<'PY'
import socket
import ssl

fixtures = "/fixtures"


def context(identity=None, ca="backend-ca"):
    ctx = ssl.create_default_context(cafile=f"{fixtures}/{ca}.crt")
    ctx.maximum_version = ssl.TLSVersion.TLSv1_2
    if identity:
        ctx.load_cert_chain(f"{fixtures}/{identity}.pem")
    return ctx


def handshake(host, port, ctx, server_name=None):
    with socket.create_connection((host, port), timeout=5) as raw:
        with ctx.wrap_socket(raw, server_hostname=server_name or host):
            pass


def reject(host, port, ctx, server_name, error_type):
    try:
        handshake(host, port, ctx, server_name)
    except error_type:
        return
    raise AssertionError(f"{host}:{port} accepted an invalid TLS connection")


for host, port in (("redis", 6379), ("s3", 9000), ("openbao", 8200),
                   ("otel-collector", 9464), ("otel-collector", 9888), ("grafana", 3000)):
    handshake(host, port, context())
    reject(host, port, context(ca="foreign-ca"), host, ssl.SSLCertVerificationError)
    reject(host, port, context(), "wrong.invalid", ssl.SSLCertVerificationError)
    print(f"PASS: {host}:{port} rejects a foreign server CA and wrong server hostname")

for host, port, identity in (
    ("loki", 3100, "collector-export"),
    ("tempo", 4318, "collector-export"),
    ("prometheus", 9090, "grafana-query"),
    ("loki", 3100, "grafana-query"),
    ("tempo", 3200, "grafana-query"),
    ("otel-collector", 4318, "otel-worker"),
):
    handshake(host, port, context(identity))
    reject(host, port, context(identity, "foreign-ca"), host, ssl.SSLCertVerificationError)
    reject(host, port, context(identity), "wrong.invalid", ssl.SSLCertVerificationError)
    reject(host, port, context(), host, ssl.SSLError)
    foreign = "collector-export" if identity == "otel-worker" else "otel-worker"
    reject(host, port, context(foreign), host, ssl.SSLError)
    print(f"PASS: {host}:{port} accepts {identity} and rejects missing or untrusted certificates")

for host in ("loki", "tempo"):
    try:
        with socket.create_connection((host, 9095), timeout=5):
            raise AssertionError(f"{host} internal gRPC is reachable from another container")
    except ConnectionRefusedError:
        print(f"PASS: {host} internal gRPC is confined to its own loopback")

PY
