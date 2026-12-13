#!/bin/sh
set -eu
umask 077

cd "$(dirname "$0")/.."
command -v openssl >/dev/null 2>&1 || { echo 'openssl is required' >&2; exit 1; }
mkdir -p secrets

if [ ! -e secrets/postgres_password ] && [ ! -e secrets/database_url ]; then
    openssl rand -hex 24 | tr -d '\n' > secrets/postgres_password
elif [ ! -s secrets/postgres_password ]; then
    echo 'missing PostgreSQL operator password; restore the existing password' >&2
    exit 1
fi

database_url() {
    printf 'postgres://%s:%s@postgres:5432/messenger?sslmode=verify-full&sslrootcert=/run/secrets/backend_ca' "$1" "$2"
}
postgres_password=$(cat secrets/postgres_password)
legacy_url="postgres://messenger:$postgres_password@postgres:5432/messenger?sslmode=disable"
if [ ! -e secrets/database_url ] || [ "$(cat secrets/database_url)" = "$legacy_url" ]; then
    database_url messenger "$postgres_password" > secrets/database_url
fi
for role in api worker relay maintenance; do
    password_file="secrets/postgres_${role}_password"
    if [ ! -e "$password_file" ]; then
        openssl rand -hex 24 | tr -d '\n' > "$password_file"
    fi
    if [ ! -s "$password_file" ]; then
        echo "empty PostgreSQL password file for $role" >&2
        exit 1
    fi
    database_url "messenger_$role" "$(cat "$password_file")" > "secrets/database_${role}_url"
done

if [ ! -e secrets/redis_password ]; then
    openssl rand -hex 24 > secrets/redis_password
fi
if [ ! -s secrets/redis_password ]; then
    echo 'empty Redis password file' >&2
    exit 1
fi
redis_hash=$(printf '%s' "$(cat secrets/redis_password)" | openssl dgst -sha256 -r | cut -d ' ' -f 1)
# Redis 7.4 checks the default user's ACL while replaying AOF transactions.
# Login as this user stays disabled, including forgotten older passwords.
printf '%s\n' 'user default off resetpass ~* &* +@all' \
    "user messenger on #$redis_hash ~session:* ~login:* +ping +hello +get +set +del +waitaof +eval +evalsha +pttl +incr +pexpire" \
    > secrets/redis.acl
# Redis reads the ACL as a non-root user. The host secrets directory is private.
chmod 700 secrets
chmod 644 secrets/redis.acl

if [ ! -e secrets/rustfs_root_access_key ] && [ ! -e secrets/rustfs_root_secret_key ]; then
    openssl rand -hex 16 > secrets/rustfs_root_access_key
    openssl rand -hex 32 > secrets/rustfs_root_secret_key
elif [ ! -s secrets/rustfs_root_access_key ] || [ ! -s secrets/rustfs_root_secret_key ]; then
    echo 'incomplete RustFS root secrets; restore the matching pair' >&2
    exit 1
fi

for prefix in s3 s3_worker s3_maintenance; do
    access="secrets/${prefix}_access_key_id"
    secret="secrets/${prefix}_secret_access_key"
    if [ ! -e "$access" ] && [ ! -e "$secret" ]; then
        openssl rand -hex 16 > "$access"
        openssl rand -hex 32 > "$secret"
    elif [ ! -s "$access" ] || [ ! -s "$secret" ]; then
        echo "incomplete $prefix credentials; restore the matching pair" >&2
        exit 1
    fi
done

python3 scripts/init-broker.py

if [ ! -e secrets/grafana_admin_password ]; then
    openssl rand -hex 24 > secrets/grafana_admin_password
fi
test -s secrets/grafana_admin_password

if [ ! -e .env ]; then
    cp .env.example .env
fi
sh scripts/init-ingress-tls.sh
sh scripts/init-backend-tls.sh
echo 'Local .env and secret files are present. Existing values were kept.'
