#!/bin/sh
set -eu
umask 077
cd "$(dirname "$0")/../../.."

tls=secrets/backend-tls
peer=$(docker compose ps -q rabbitmq)
test -n "$peer" || { echo 'Start the Compose stand before running the broker probe.' >&2; exit 1; }
fixtures=$(mktemp -d)
trap 'rm -rf "$fixtures"' EXIT
trap 'exit 1' HUP INT TERM
cp "$tls/ca/ca.crt" "$fixtures/backend-ca.crt"
for producer in worker relay; do
    cp "$tls/broker-$producer/tls.crt" "$fixtures/$producer.crt"
    cp "$tls/broker-$producer/tls.key" "$fixtures/$producer.key"
done

issue_test_client() {
    label=$1
    san=$2
    issuer=$3
    openssl req -new -newkey rsa:2048 -nodes -subj '/CN=broker-relay' \
        -keyout "$fixtures/$label.key" -out "$fixtures/$label.csr" >/dev/null 2>&1
    printf '%s\n' 'basicConstraints=critical,CA:FALSE' 'keyUsage=critical,digitalSignature' \
        'extendedKeyUsage=clientAuth' "subjectAltName=DNS:$san" > "$fixtures/$label.ext"
    openssl x509 -req -days 1 -set_serial "0x$(openssl rand -hex 16)" \
        -in "$fixtures/$label.csr" -extfile "$fixtures/$label.ext" -CA "$issuer/ca.crt" -CAkey "$issuer/ca.key" \
        -out "$fixtures/$label.crt" >/dev/null 2>&1
    openssl verify -purpose sslclient -CAfile "$issuer/ca.crt" "$fixtures/$label.crt" >/dev/null
}
issue_test_client wrong-san broker-unknown "$tls/broker-client-ca"
issue_test_client foreign broker-relay "$tls/telemetry-client-ca"

arch=$(docker version --format '{{.Server.Arch}}')
GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -o "$fixtures/probe" ./tests/integration/security/brokerprobe
docker run --rm --network "container:$peer" -v "$fixtures:/fixtures:ro" \
    "${OTEL_MTLS_PROBE_IMAGE:-python:3.12-alpine}" /fixtures/probe
