#!/usr/bin/env python3
"""Check scoped AppRole access against the running local OpenBao instance."""
import json
import os
from pathlib import Path
import ssl
import sys
import urllib.error

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "scripts"))
from openbao import APIError, OpenBao, ROLE_DIR, ROLES


def denied(client, method, path, payload=None, token=None, statuses=(403,)):
    try:
        client.request(method, path, payload, token)
    except APIError as error:
        if error.status in statuses:
            return
        raise
    raise AssertionError(f"OpenBao allowed forbidden operation {method} {path}")


address = "https://localhost:" + os.environ.get("OPENBAO_PORT", "18200")
client = OpenBao(address, ROOT / "secrets/backend-tls/ca/ca.crt")
wrong_ca = OpenBao(address, ROOT / "secrets/ingress-tls/ca/ca.crt")
try:
    wrong_ca.request("GET", "sys/init")
except urllib.error.URLError as error:
    if not isinstance(error.reason, ssl.SSLCertVerificationError):
        raise
else:
    raise AssertionError("OpenBao accepted TLS without a trusted certificate")
print("PASS: OpenBao server trust is verified")

roles = {name: json.loads((ROLE_DIR / (name + ".json")).read_text()) for name in ROLES}
denied(client, "POST", "auth/approle/login", {"role_id": roles["api"]["role_id"]}, statuses=(400, 403))
denied(client, "POST", "auth/approle/login",
       {"role_id": roles["api"]["role_id"], "secret_id": roles["worker"]["secret_id"]}, statuses=(400, 403))
print("PASS: a RoleID alone or paired with another role's SecretID cannot authenticate")

for role, credentials in roles.items():
    auth = client.request("POST", "auth/approle/login", credentials)["auth"]
    token = auth["client_token"]
    own = "kv/data/mobile-backend/" + role
    try:
        assert 0 < auth["lease_duration"] <= 300
        assert auth["policies"] == ["mobile-backend-" + role]
        values = client.request("GET", own, token=token)["data"]["data"]
        assert set(values) == set(ROLES[role])
        for sibling in roles:
            if sibling != role:
                denied(client, "GET", "kv/data/mobile-backend/" + sibling, token=token)
        denied(client, "POST", own, {"data": values}, token)
        denied(client, "PUT", "sys/policies/acl/test-policy-probe",
               {"policy": 'path "kv/data/mobile-backend/absent" { capabilities = ["read"] }'}, token)
    finally:
        client.request("POST", "auth/token/revoke-self", token=token)
    denied(client, "GET", own, token=token)
    print(f"PASS: {role} reads its scoped secret, cannot write or read other roles, and loses access at revocation")
