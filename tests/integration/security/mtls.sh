#!/bin/sh
set -eu
umask 077

cd "$(dirname "$0")/../../.."
ca_dir=secrets/backend-tls/ca
lb=$(docker compose ps -q lb)
replicas=$(docker compose ps -q api)
if [ -z "$lb" ] || [ -z "$replicas" ]; then
    echo 'Start the Compose stand before running the mTLS probe.' >&2
    exit 1
fi

network=$(docker inspect --format '{{range $name, $settings := .NetworkSettings.Networks}}{{println $name}}{{end}}' "$lb" | head -n 1)
set --
for replica in $replicas; do
    if [ "$(docker inspect --format '{{len .HostConfig.PortBindings}}' "$replica")" != 0 ]; then
        echo 'API replica has a published port.' >&2
        exit 1
    fi
    address=$(docker inspect --format "{{with index .NetworkSettings.Networks \"$network\"}}{{.IPAddress}}{{end}}" "$replica")
    if [ -z "$address" ]; then
        echo 'API replica has no address on the LB network.' >&2
        exit 1
    fi
    set -- "$@" "$address"
done

fixtures=$(mktemp -d)
trap 'rm -rf "$fixtures"' EXIT
trap 'exit 1' HUP INT TERM
cp "$ca_dir/ca.crt" "$fixtures/backend-ca.crt"
cp secrets/backend-tls/lb.pem "$fixtures/lb.pem"

openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=Lab 7 test foreign CA' \
    -addext 'basicConstraints=critical,CA:TRUE,pathlen:0' \
    -addext 'keyUsage=critical,keyCertSign,cRLSign' \
    -keyout "$fixtures/foreign-ca.key" -out "$fixtures/foreign-ca.crt"

client_cert() {
    name=$1
    san=$2
    issuer_cert=$3
    issuer_key=$4
    openssl req -new -newkey rsa:2048 -nodes -subj '/CN=lb' \
        -keyout "$fixtures/$name.key" -out "$fixtures/$name.csr"
    printf 'basicConstraints=critical,CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=clientAuth\nsubjectAltName=DNS:%s\n' "$san" > "$fixtures/$name.ext"
    openssl x509 -req -days 1 -set_serial "0x$(openssl rand -hex 16)" \
        -in "$fixtures/$name.csr" -CA "$issuer_cert" -CAkey "$issuer_key" \
        -extfile "$fixtures/$name.ext" -out "$fixtures/$name.crt"
    cat "$fixtures/$name.crt" "$fixtures/$name.key" > "$fixtures/$name.pem"
}

client_cert foreign lb "$fixtures/foreign-ca.crt" "$fixtures/foreign-ca.key"
client_cert wrong wrong-service "$ca_dir/ca.crt" "$ca_dir/ca.key"
rm "$fixtures/foreign-ca.key" "$fixtures/foreign.key" "$fixtures/wrong.key"

# Probe the replicas from the LB network namespace without publishing test ports.
docker run --rm -i --network "container:$lb" -v "$fixtures:/fixtures:ro" \
    "${MTLS_PROBE_IMAGE:-python:3.12-alpine}" python - "$@" <<'PY'
import http.client
import socket
import ssl
import sys


def ready(address, certificate=None):
    context = ssl.create_default_context(cafile="/fixtures/backend-ca.crt")
    if certificate is not None:
        context.load_cert_chain(f"/fixtures/{certificate}.pem")
    with socket.create_connection((address, 8080), timeout=5) as conn:
        with context.wrap_socket(conn, server_hostname="api") as tls:
            tls.sendall(b"GET /health/ready HTTP/1.1\r\nHost: api\r\nConnection: close\r\n\r\n")
            with http.client.HTTPResponse(tls) as response:
                response.begin()
                return response.status


for address in sys.argv[1:]:
    if ready(address, "lb") != 200:
        raise AssertionError(f"{address}: allowed LB certificate did not get HTTP 200")
    for certificate, label in (
        (None, "no client certificate"),
        ("foreign", "certificate from a foreign CA"),
        ("wrong", "certificate with an unauthorized SAN"),
    ):
        try:
            ready(address, certificate)
        except ssl.SSLError as error:
            print(f"PASS {address}: rejected {label} ({error.reason})")
        else:
            raise AssertionError(f"{address}: accepted {label}")
    try:
        with socket.create_connection((address, 8081), timeout=2):
            raise AssertionError(f"{address}: loopback readiness port reached from the network")
    except ConnectionRefusedError:
        pass
    print(f"PASS {address}: LB accepted; local readiness port is isolated")
PY
