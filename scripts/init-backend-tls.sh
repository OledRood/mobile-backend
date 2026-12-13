#!/bin/sh
set -eu
umask 077

cd "$(dirname "$0")/.."
command -v openssl >/dev/null 2>&1 || { echo 'openssl is required' >&2; exit 1; }

tls_dir=secrets/backend-tls
ca_dir=$tls_dir/ca
ca_cert=$ca_dir/ca.crt
ca_key=$ca_dir/ca.key
api_dir=$tls_dir/api
lb_bundle=$tls_dir/lb.pem
work_dir=$tls_dir/.bootstrap
rotate=
if [ "$#" -ne 0 ]; then
    case "${1:-}:${2:-}:$#" in
        --rotate:lb:2|--rotate:otel-api:2|--rotate:otel-worker:2|--rotate:otel-relay:2) rotate=$2 ;;
        *) echo "Usage: $0 [--rotate {lb|otel-api|otel-worker|otel-relay}]" >&2; exit 2 ;;
    esac
fi

mkdir -p "$tls_dir"
chmod 700 "$tls_dir"
if ! mkdir "$work_dir"; then
    echo "Cannot create $work_dir. Check for an active or interrupted TLS bootstrap." >&2
    exit 1
fi
trap 'rm -rf "$work_dir"' EXIT
trap 'exit 1' HUP INT TERM

create_ca() {
    target=$1
    title=$2
    mkdir "$work_dir/authority"
    openssl req -x509 -newkey rsa:2048 -nodes -sha256 -days 365 \
        -subj "/CN=$title" \
        -addext 'basicConstraints=critical,CA:TRUE,pathlen:0' \
        -addext 'keyUsage=critical,keyCertSign,cRLSign' \
        -keyout "$work_dir/authority/ca.key" -out "$work_dir/authority/ca.crt"
    chmod 644 "$work_dir/authority/ca.crt"
    mv "$work_dir/authority" "$target"
}

if [ ! -e "$ca_dir" ] && [ ! -e "$api_dir" ] && [ ! -e "$lb_bundle" ]; then
    create_ca "$ca_dir" 'HighLoad Lab 7 Backend CA'
fi

if [ ! -s "$ca_cert" ] || [ ! -s "$ca_key" ]; then
    echo "Incomplete backend CA in $ca_dir. Restore the matching certificate and key." >&2
    exit 1
fi

issue_leaf() {
    name=$1
    usage=$2
    mkdir "$work_dir/$name"
    openssl req -new -newkey rsa:2048 -nodes -subj "/CN=$name" \
        -keyout "$work_dir/$name/tls.key" -out "$work_dir/$name.csr"
    cat > "$work_dir/$name.ext" <<EOF
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature
extendedKeyUsage=$usage
subjectAltName=DNS:$name${3:-}
EOF
    openssl x509 -req -sha256 -days 90 -set_serial "0x$(openssl rand -hex 16)" \
        -in "$work_dir/$name.csr" -CA "${4:-$ca_cert}" -CAkey "${5:-$ca_key}" \
        -extfile "$work_dir/$name.ext" -out "$work_dir/$name/tls.crt"
}

if [ ! -e "$api_dir" ]; then
    issue_leaf api serverAuth
    # Compose mounts the key into a non-root container. The host directory is private.
    chmod 644 "$work_dir/api/tls.crt" "$work_dir/api/tls.key"
    mv "$work_dir/api" "$api_dir"
fi
if [ ! -s "$api_dir/tls.key" ]; then
    echo "Missing API TLS key in $api_dir. Restore the matching certificate and key." >&2
    exit 1
fi
openssl verify -purpose sslserver -verify_hostname api -CAfile "$ca_cert" "$api_dir/tls.crt"

if [ ! -e "$lb_bundle" ] || [ "$rotate" = lb ]; then
    issue_leaf lb clientAuth
    cat "$work_dir/lb/tls.crt" "$work_dir/lb/tls.key" > "$work_dir/lb.pem"
    chmod 644 "$work_dir/lb.pem"
    openssl verify -purpose sslclient -verify_hostname lb -CAfile "$ca_cert" "$work_dir/lb.pem"
    mv "$work_dir/lb.pem" "$lb_bundle"
fi
openssl verify -purpose sslclient -verify_hostname lb -CAfile "$ca_cert" "$lb_bundle"
for service in postgres redis rabbitmq s3 otel-collector prometheus loki tempo grafana openbao; do
    names=
    case "$service" in
        postgres|prometheus|loki|tempo|grafana|openbao) names=',DNS:localhost,IP:127.0.0.1' ;;
    esac
    if [ ! -e "$tls_dir/$service" ]; then
        issue_leaf "$service" serverAuth "$names"
        chmod 644 "$work_dir/$service/tls.crt" "$work_dir/$service/tls.key"
        mv "$work_dir/$service" "$tls_dir/$service"
    fi
    test -s "$tls_dir/$service/tls.key"
    openssl verify -purpose sslserver -verify_hostname "$service" \
        -CAfile "$ca_cert" "$tls_dir/$service/tls.crt"
done
telemetry_ca=$tls_dir/telemetry-client-ca
if [ ! -e "$telemetry_ca" ]; then
    create_ca "$telemetry_ca" 'HighLoad Lab 7 Telemetry Clients CA'
fi
issue_clients() {
    issuer=$1
    shift
    for client in "$@"; do
        if [ ! -e "$tls_dir/$client" ]; then
            issue_leaf "$client" clientAuth '' "$issuer/ca.crt" "$issuer/ca.key"
            chmod 644 "$work_dir/$client/tls.crt" "$work_dir/$client/tls.key"
            mv "$work_dir/$client" "$tls_dir/$client"
        fi
        test -s "$tls_dir/$client/tls.key"
        openssl verify -purpose sslclient -verify_hostname "$client" \
            -CAfile "$issuer/ca.crt" "$tls_dir/$client/tls.crt"
    done
}
issue_clients "$telemetry_ca" collector-export grafana-query operator-observe

python3 scripts/otel_pki.py bootstrap
case "$rotate" in
    otel-*) python3 scripts/otel_pki.py rotate --role "${rotate#otel-}" ;;
esac
broker_ca=$tls_dir/broker-client-ca
if [ ! -e "$broker_ca" ]; then
    create_ca "$broker_ca" 'HighLoad Lab 7 Broker Clients CA'
fi
issue_clients "$broker_ca" broker-worker broker-relay
printf 'Backend mTLS is ready. Services trust: %s\n' "$ca_cert"
