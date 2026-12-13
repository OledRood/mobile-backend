#!/usr/bin/env python3
"""Operator commands for the local OpenBao instance. Output contains statuses only."""
import argparse
import fcntl
import json
import os
from pathlib import Path
import secrets
import ssl
import subprocess
import sys
import tempfile
import time
import urllib.error
from urllib.parse import urlsplit
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
SECRETS = ROOT / "secrets"
ROLE_DIR = SECRETS / "openbao-roles"
ROLES = {
    "api": {
        "database_url": "database_api_url",
        "redis_password": "redis_password",
        "s3_access_key_id": "s3_access_key_id",
        "s3_secret_access_key": "s3_secret_access_key",
    },
    "worker": {
        "database_url": "database_worker_url",
        "s3_access_key_id": "s3_worker_access_key_id",
        "s3_secret_access_key": "s3_worker_secret_access_key",
    },
    "relay": {
        "database_url": "database_relay_url",
    },
    "maintenance": {
        "database_url": "database_maintenance_url",
        "s3_access_key_id": "s3_maintenance_access_key_id",
        "s3_secret_access_key": "s3_maintenance_secret_access_key",
    },
}


class APIError(RuntimeError):
    def __init__(self, path, status):
        super().__init__(f"OpenBao {path} returned HTTP {status}")
        self.status = status


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, request, fp, code, message, headers, new_url):
        return None


class OpenBao:
    def __init__(self, address, ca_file):
        origin = urlsplit(address)
        if (origin.scheme != "https" or not origin.hostname or origin.username is not None
                or origin.path.rstrip("/") or origin.query or origin.fragment):
            raise ValueError("OpenBao address must be an HTTPS origin")
        self.base = address.rstrip("/") + "/v1/"
        context = ssl.create_default_context(cafile=str(ca_file))
        self.opener = urllib.request.build_opener(NoRedirect(), urllib.request.HTTPSHandler(context=context))

    def request(self, method, path, payload=None, token=None):
        headers = {}
        if payload is not None:
            headers["Content-Type"] = "application/json"
        if token:
            headers["X-Vault-Token"] = token
        body = json.dumps(payload).encode() if payload is not None else None
        request = urllib.request.Request(self.base + path, data=body, headers=headers, method=method)
        try:
            timeout = 40 if method == "POST" and path in ("sys/init", "sys/unseal") else 5
            with self.opener.open(request, timeout=timeout) as response:
                if response.status == 204:
                    return {}
                data = response.read(1024 * 1024 + 1)
        except urllib.error.HTTPError as error:
            error.close()
            raise APIError(path, error.code) from None
        if len(data) > 1024 * 1024:
            raise RuntimeError("OpenBao response too large")
        return json.loads(data)


def init(client, operator_file):
    deadline = time.monotonic() + 20
    while True:
        try:
            initialized = client.request("GET", "sys/init")["initialized"]
            break
        except (urllib.error.URLError, TimeoutError):
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.5)
    if initialized:
        raise RuntimeError("OpenBao is initialized; keep the existing operator file")
    with operator_file.open("x") as output:
        data = client.request("POST", "sys/init", {"secret_shares": 3, "secret_threshold": 2})
        json.dump({"keys_base64": data["keys_base64"], "root_token": data["root_token"]}, output)
        output.write("\n")
        output.flush()
        os.fsync(output.fileno())
    print("OpenBao initialized. Operator material saved to the protected file.")


def unseal(client, operator):
    state = client.request("GET", "sys/seal-status")
    for share in operator["keys_base64"]:
        if not state["sealed"]:
            break
        state = client.request("POST", "sys/unseal", {"key": share})
    if state["sealed"]:
        raise RuntimeError("OpenBao is still sealed")
    print("OpenBao is unsealed.")


def issue_role(client, token, role):
    path = "auth/approle/role/" + role
    role_id = client.request("GET", path + "/role-id", token=token)["data"]["role_id"]
    issued = client.request("POST", path + "/secret-id", {}, token=token)["data"]
    destination = ROLE_DIR / (role + ".json")
    old = json.loads(destination.read_text()) if destination.exists() else None
    staged = destination.with_suffix(".tmp")
    with staged.open("x") as writer:
        json.dump({"role_id": role_id, "secret_id": issued["secret_id"]}, writer)
        writer.write("\n")
    # Compose's file mount must be readable by the service user; the host directory is private.
    staged.chmod(0o644)
    staged.replace(destination)
    if old:
        client.request("POST", path + "/secret-id/destroy", {"secret_id": old["secret_id"]}, token=token)
    print(f"AppRole credential issued for {role}.")


def provision(client, token):
    if "kv/" not in client.request("GET", "sys/mounts", token=token):
        client.request("POST", "sys/mounts/kv", {"type": "kv", "options": {"version": "2"}}, token=token)
    if "approle/" not in client.request("GET", "sys/auth", token=token):
        client.request("POST", "sys/auth/approle", {"type": "approle"}, token=token)
    ROLE_DIR.mkdir(mode=0o700, exist_ok=True)
    ROLE_DIR.chmod(0o700)
    for role, files in ROLES.items():
        path = "kv/data/mobile-backend/" + role
        values = {key: (SECRETS / filename).read_text().strip() for key, filename in files.items()}
        if not all(values.values()):
            raise RuntimeError(f"empty bootstrap value for {role}")
        client.request("POST", path, {"data": values}, token=token)
        policy = (
            f'path "{path}" {{ capabilities = ["read"] }}\n'
            'path "auth/token/revoke-self" { capabilities = ["update"] }\n'
        )
        client.request("PUT", "sys/policies/acl/mobile-backend-" + role, {"policy": policy}, token=token)
        client.request("POST", "auth/approle/role/" + role, {
            "bind_secret_id": True,
            "token_policies": ["mobile-backend-" + role],
            "token_no_default_policy": True,
            "token_type": "service",
            "token_ttl": "5m",
            "token_max_ttl": "5m",
            "token_explicit_max_ttl": "5m",
            "secret_id_ttl": "24h",
        }, token=token)
        issue_role(client, token, role)


def write_private(path, value):
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False) as staged:
        try:
            staged.write(value)
            staged.flush()
            os.fsync(staged.fileno())
            Path(staged.name).replace(path)
        finally:
            Path(staged.name).unlink(missing_ok=True)


def rotate_database_password(client, token, role):
    password_file = SECRETS / f"postgres_{role}_password"
    url_file = SECRETS / ROLES[role]["database_url"]
    candidate = password_file.with_suffix(".pending")
    path = "kv/data/mobile-backend/" + role
    # Keep one candidate across retries, including a failure between PostgreSQL and KV.
    with password_file.with_suffix(".lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        current = client.request("GET", path, token=token)["data"]
        values = current["data"]
        if not candidate.exists():
            if values["database_url"] != url_file.read_text().strip():
                raise RuntimeError("OpenBao and the local database bootstrap disagree")
            write_private(candidate, secrets.token_hex(24))
        password = candidate.read_text().strip()
        address = urlsplit(values["database_url"])
        principal = "messenger_" + role
        if address.username != principal or address.hostname != "postgres" or not password:
            raise RuntimeError("Unexpected local PostgreSQL role or pending password")
        new_url = address._replace(netloc=f"{principal}:{password}@postgres:{address.port or 5432}").geturl()
        # psql hashes the new password with SCRAM before sending ALTER ROLE. It reads prompts from stdin.
        result = subprocess.run(
            ["docker", "compose", "exec", "-T", "postgres", "psql", "-X", "-U", "messenger",
             "-d", "messenger", "-v", "ON_ERROR_STOP=1", "-c", r"\password " + principal],
            cwd=ROOT, input=(password + "\n") * 2, text=True,
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=20,
        )
        if result.returncode:
            raise RuntimeError("PostgreSQL password update failed. Retry with the staged candidate.")
        if values["database_url"] != new_url:
            values["database_url"] = new_url
            client.request("POST", path, {
                "data": values, "options": {"cas": current["metadata"]["version"]},
            }, token=token)
        write_private(password_file, password)
        write_private(url_file, new_url)
        # Discard the one-shot container's previous file mount before a future Compose up.
        refreshed = subprocess.run(
            ["docker", "compose", "up", "--no-start", "--no-deps", "--force-recreate",
             "--no-build", "postgres-access"],
            cwd=ROOT, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=60,
        )
        if refreshed.returncode:
            raise RuntimeError("Could not refresh PostgreSQL bootstrap mounts. Retry with the staged candidate.")
        candidate.unlink()
    print(f"PostgreSQL password and OpenBao DSN rotated for {role}. Recreate the service to reload.")


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=("init", "unseal", "provision", "issue", "rotate-db"))
    parser.add_argument("--operator-file", type=Path, required=True)
    parser.add_argument("--role", choices=ROLES)
    parser.add_argument("--address", default="https://localhost:" + os.environ.get("OPENBAO_PORT", "18200"))
    parser.add_argument("--ca-file", type=Path, default=SECRETS / "backend-tls/ca/ca.crt")
    args = parser.parse_args()
    client = OpenBao(args.address, args.ca_file)
    if args.command == "init":
        init(client, args.operator_file)
        return
    if args.operator_file.stat().st_mode & 0o077:
        raise RuntimeError("operator file must be accessible only to its owner")
    operator = json.loads(args.operator_file.read_text())
    if args.command == "unseal":
        unseal(client, operator)
    elif args.command == "provision":
        provision(client, operator["root_token"])
    else:
        if not args.role:
            parser.error("--role is required for issue and rotate-db")
        if args.command == "issue":
            issue_role(client, operator["root_token"], args.role)
        else:
            rotate_database_password(client, operator["root_token"], args.role)


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, KeyError, subprocess.TimeoutExpired) as error:
        # Keep server responses, credentials and key shares out of output.
        if isinstance(error, (APIError, RuntimeError)):
            sys.exit(str(error))
        sys.exit(f"OpenBao operator operation failed ({type(error).__name__})")
