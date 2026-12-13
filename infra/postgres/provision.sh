#!/bin/sh
set -eu

export PGPASSWORD="$(cat /run/secrets/postgres_password)"
export PGHOST=postgres PGUSER=messenger PGDATABASE=messenger PGSSLMODE=verify-full
export PGSSLROOTCERT=/run/secrets/backend_ca
export api_password="$(cat /run/secrets/postgres_api_password)"
export worker_password="$(cat /run/secrets/postgres_worker_password)"
export relay_password="$(cat /run/secrets/postgres_relay_password)"
export maintenance_password="$(cat /run/secrets/postgres_maintenance_password)"
psql -X -q -v ON_ERROR_STOP=1 -f /provision.sql
