#!/bin/sh
set -eu
export TLS_DATA_CA="$(cat /run/secrets/backend_ca)"
export TLS_DATA_CERT="$(cat /run/secrets/grafana_client_cert)"
export TLS_DATA_KEY="$(cat /run/secrets/grafana_client_key)"
exec /run.sh
