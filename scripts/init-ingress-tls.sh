#!/bin/sh
set -eu
umask 077

cd "$(dirname "$0")/.."
command -v openssl >/dev/null 2>&1 || { echo 'openssl is required' >&2; exit 1; }

tls_dir=secrets/ingress-tls
ca_dir=$tls_dir/ca
ca_cert=$ca_dir/ca.crt
ca_key=$ca_dir/ca.key
bundle=$tls_dir/haproxy.pem
work_dir=$tls_dir/.bootstrap

mkdir -p "$tls_dir"
chmod 700 "$tls_dir"
if ! mkdir "$work_dir"; then
    echo "Cannot create $work_dir. Check for an active or interrupted TLS bootstrap." >&2
    exit 1
fi
trap 'rm -rf "$work_dir"' EXIT
trap 'exit 1' HUP INT TERM

if [ ! -e "$ca_dir" ] && [ ! -e "$bundle" ]; then
    mkdir "$work_dir/ca"
    openssl req -x509 -newkey rsa:2048 -nodes -sha256 -days 365 \
        -subj '/CN=HighLoad Lab 7 Local Ingress CA' \
        -addext 'basicConstraints=critical,CA:TRUE,pathlen:0' \
        -addext 'keyUsage=critical,keyCertSign,cRLSign' \
        -keyout "$work_dir/ca/ca.key" -out "$work_dir/ca/ca.crt"
    mv "$work_dir/ca" "$ca_dir"
fi

if [ ! -s "$ca_cert" ] || [ ! -s "$ca_key" ]; then
    echo "Incomplete ingress CA in $ca_dir. Restore the matching certificate and key." >&2
    exit 1
fi

if [ ! -e "$bundle" ]; then
    openssl req -new -newkey rsa:2048 -nodes -subj '/CN=localhost' \
        -keyout "$work_dir/haproxy.key" -out "$work_dir/haproxy.csr"
    cat > "$work_dir/server.ext" <<'EOF'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
subjectAltName=DNS:localhost,IP:127.0.0.1
EOF
    openssl x509 -req -sha256 -days 90 -set_serial "0x$(openssl rand -hex 16)" \
        -in "$work_dir/haproxy.csr" -CA "$ca_cert" -CAkey "$ca_key" \
        -extfile "$work_dir/server.ext" -out "$work_dir/haproxy.crt"
    openssl verify -purpose sslserver -verify_hostname localhost \
        -CAfile "$ca_cert" "$work_dir/haproxy.crt"
    cat "$work_dir/haproxy.crt" "$work_dir/haproxy.key" > "$work_dir/haproxy.pem"
    # Compose mounts the file into a non-root container. The host directory is private.
    chmod 644 "$work_dir/haproxy.pem"
    mv "$work_dir/haproxy.pem" "$bundle"
else
    openssl verify -purpose sslserver -verify_hostname localhost -CAfile "$ca_cert" "$bundle"
fi
printf 'Ingress TLS is ready. Client CA: %s\n' "$ca_cert"
