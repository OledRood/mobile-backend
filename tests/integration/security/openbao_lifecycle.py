#!/usr/bin/env python3
"""Exercise rotation and sealed startup on a disposable Compose stand."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import time

ROOT = Path(__file__).resolve().parents[3]
sys.path[:0] = [str(ROOT / "scripts"), str(ROOT / "tests")]
from client import Client
from openbao import APIError, OpenBao, ROLE_DIR, SECRETS, issue_role, rotate_database_password, unseal


def docker(*args, stdin=None):
    return subprocess.run(
        ["docker", *args], cwd=ROOT, input=stdin, text=True, capture_output=True, timeout=100,
    )


def compose(*args):
    result = docker("compose", *args)
    if result.returncode:
        raise RuntimeError(f"Compose operation {args[0]} failed")
    return result.stdout.strip()


def images(service):
    containers = compose("ps", "-q", service).splitlines()
    assert containers, f"{service} needs running instances"
    result = docker("inspect", "-f", "{{.Image}}", *containers)
    assert result.returncode == 0
    return set(result.stdout.splitlines())


def postgres(password):
    return docker("compose", "exec", "-T", "postgres", "sh", "-ec", '''
        IFS= read -r PGPASSWORD
        export PGPASSWORD PGHOST=postgres PGUSER=messenger_api PGDATABASE=messenger
        export PGSSLROOTCERT=/run/secrets/backend_ca PGSSLMODE=verify-full
        psql -XAt -c 'SELECT 1'
    ''', stdin=password + "\n")


def rejected(action, *statuses):
    try:
        action()
    except APIError as error:
        if error.status in statuses:
            return
        raise
    raise AssertionError("OpenBao accepted the unavailable credential")


parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--operator-file", type=Path, required=True)
args = parser.parse_args()
os.umask(0o077)
assert args.operator_file.stat().st_mode & 0o077 == 0
operator = json.loads(args.operator_file.read_text())
root = operator["root_token"]
bao = OpenBao("https://localhost:" + os.environ.get("OPENBAO_PORT", "18200"),
              SECRETS / "backend-tls/ca/ca.crt")
app = Client(os.environ.get("BASE_URL"), os.environ.get("CA_FILE", "secrets/ingress-tls/ca/ca.crt"))
actor = app.user("lifecycle")
api_images = images("api")
app_role_file = ROLE_DIR / "api.json"
old_role = json.loads(app_role_file.read_text())
login = "auth/approle/login"

role = "auth/approle/role/api"
expiring = bao.request("POST", role + "/secret-id", {"ttl": "8s"}, token=root)["data"]
assert 0 < expiring["secret_id_ttl"] <= 8
credentials = {"role_id": old_role["role_id"], "secret_id": expiring["secret_id"]}
token = bao.request("POST", login, credentials)["auth"]["client_token"]
bao.request("POST", "auth/token/revoke-self", token=token)
time.sleep(expiring["secret_id_ttl"] + 1)
rejected(lambda: bao.request("POST", login, credentials), 400, 403)
print("PASS: expired test SecretID is rejected", flush=True)

bao.request("POST", "sys/seal", token=root)
try:
    rejected(lambda: bao.request("POST", login, json.loads(app_role_file.read_text())), 503)
    blocked = docker("compose", "exec", "-T", "--index", "1", "api", "/app/server")
    assert blocked.returncode and "OpenBao login returned HTTP 503" in blocked.stderr
    app.call("GET", "/api/v1/users/me", actor=actor)
    print("PASS: sealed OpenBao blocks API startup while the existing API serves its valid session", flush=True)
finally:
    unseal(bao, operator)
issue_role(bao, root, "api")
rejected(lambda: bao.request("POST", login, old_role), 400, 403)
print("PASS: previous API SecretID is rejected after rotation", flush=True)

old_password = (SECRETS / "postgres_api_password").read_text().strip()
assert postgres(old_password).stdout.strip() == "1"
rotate_database_password(bao, root, "api")
new_password = (SECRETS / "postgres_api_password").read_text().strip()
compose("up", "-d", "--no-deps", "postgres-access")
compose("wait", "postgres-access")
assert postgres(new_password).stdout.strip() == "1"
failure = postgres(old_password)
assert failure.returncode and "password authentication failed" in failure.stderr
print("PASS: new PostgreSQL password works over verify-full, previous password is rejected", flush=True)

compose("up", "-d", "--no-deps", "--force-recreate", "--no-build", "--wait", "--wait-timeout", "60", "api")
assert images("api") == api_images
app.call("GET", "/api/v1/users/me", actor=actor)
print("PASS: both API replicas reload the new credentials from OpenBao on the same images")
