#!/bin/sh
set -eu

install -o postgres -g postgres -m 0600 /run/secrets/postgres_tls_key /var/run/postgresql/server.key
exec docker-entrypoint.sh postgres \
    -c ssl=on -c ssl_min_protocol_version=TLSv1.2 \
    -c ssl_cert_file=/run/secrets/postgres_tls_cert \
    -c ssl_key_file=/var/run/postgresql/server.key \
    -c hba_file=/etc/postgresql/lab-pg_hba.conf "$@"
