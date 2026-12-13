#!/usr/bin/env python3
"""Operator-managed PKI for the clients of the laboratory's OTLP listener."""
import argparse
from datetime import datetime, timedelta, timezone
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

ROOT = Path(__file__).resolve().parents[1]
TLS = ROOT / "secrets/backend-tls"
PKI = TLS / "otel-ingest-ca"
STATE = PKI / "state.json"
TRUST = PKI / "trust.pem"
REVOKED = PKI / "revoked.sha256"
ROLES = ("api", "relay", "worker")
TTL = 86400
RENEW_BEFORE = 14400

# This index lives only during one signing operation. The append-only audit
# records issuance and HAProxy enforces revocation against the leaf digest.
CA_CONFIG = """[ca]
default_ca = signer
[signer]
database = index.txt
serial = serial
new_certs_dir = .
default_md = sha256
policy = names
[names]
commonName = supplied
"""


def run(*args, cwd=ROOT, timeout=30, check=True):
    result = subprocess.run(args, cwd=cwd, capture_output=True, timeout=timeout)
    if check and result.returncode:
        # OpenSSL or Docker may include unexpected configuration in the error.
        raise RuntimeError(f"{args[0]} {args[1]} returned exit status {result.returncode}")
    return result


def write(path, data, mode=0o600):
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False) as staged:
        try:
            staged.write(data)
            staged.flush()
            os.fchmod(staged.fileno(), mode)
            os.fsync(staged.fileno())
            Path(staged.name).replace(path)
        finally:
            Path(staged.name).unlink(missing_ok=True)


def audit(event, **details):
    entry = {"at": datetime.now(timezone.utc).isoformat(), "event": event, **details}
    with (PKI / "audit.jsonl").open("a") as log:
        log.write(json.dumps(entry) + "\n")
        log.flush()
        os.fsync(log.fileno())


def digest(path):
    line = run("openssl", "x509", "-in", str(path), "-noout", "-fingerprint", "-sha256").stdout
    return line.decode().strip().split("=", 1)[1].replace(":", "").lower()


def expires_at(path):
    line = run("openssl", "x509", "-in", str(path), "-noout", "-enddate").stdout
    return ssl.cert_time_to_seconds(line.decode().strip().split("=", 1)[1])


def client_file(role):
    return TLS / f"otel-client-{role}/client.pem"


def issuer_dir(issuer):
    return PKI / "issuers" / issuer


def read_state():
    return json.loads(STATE.read_text())


def save_state(state):
    write(STATE, (json.dumps(state) + "\n").encode())


def create_issuer(legacy=False):
    with tempfile.TemporaryDirectory(dir=PKI) as tmp:
        staged = Path(tmp)
        ca, key = staged / "ca.crt", staged / "ca.key"
        if legacy:
            ca.write_bytes((PKI / "ca.crt").read_bytes())
            key.write_bytes((PKI / "ca.key").read_bytes())
        else:
            run("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-sha256", "-days", "365",
                "-subj", "/CN=HighLoad Lab 7 OTel Ingest " + secrets.token_hex(6),
                "-addext", "basicConstraints=critical,CA:TRUE,pathlen:0",
                "-addext", "keyUsage=critical,keyCertSign,cRLSign",
                "-out", str(ca), "-keyout", str(key))
        issuer = digest(ca)
        if not issuer_dir(issuer).is_dir():
            # Install the pair together, with directory and key private to the operator.
            staged.rename(issuer_dir(issuer))
            audit("issuer-imported" if legacy else "issuer-created", issuer=issuer)
        return issuer


def sync_trust(state):
    trusted = sorted(filter(None, (state["active"], state.get("next"), state.get("previous"))))
    pem = b"".join((issuer_dir(issuer) / "ca.crt").read_bytes() for issuer in trusted)
    if not TRUST.exists() or TRUST.read_bytes() != pem:
        write(TRUST, pem, 0o644)


def verify(path, issuer, role):
    return run("openssl", "verify", "-purpose", "sslclient", "-verify_hostname", f"otel-{role}",
               "-CAfile", str(issuer_dir(issuer) / "ca.crt"), str(path), check=False).returncode == 0


def issue(role, issuer, ttl):
    identity = f"otel-{role}"
    authority = issuer_dir(issuer)
    if expires_at(authority / "ca.crt") <= time.time() + ttl:
        raise RuntimeError("Issuer expires before the requested leaf. Roll over the client CA.")
    destination = client_file(role)
    destination.parent.mkdir(mode=0o755, exist_ok=True)
    # The host TLS directory is private. The per-role directory must be
    # traversable by the non-root application through its read-only bind mount.
    destination.parent.chmod(0o755)
    with tempfile.TemporaryDirectory(dir=PKI) as tmp:
        staged = Path(tmp)
        (staged / "index.txt").touch()
        (staged / "serial").write_text("01\n")
        (staged / "ca.cnf").write_text(CA_CONFIG + f"""
[leaf]
basicConstraints = critical,CA:FALSE
keyUsage = critical,digitalSignature
extendedKeyUsage = clientAuth
subjectAltName = DNS:{identity}
""")
        run("openssl", "req", "-new", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1",
            "-nodes", "-subj", f"/CN={identity}", "-keyout", "leaf.key", "-out", "leaf.csr", cwd=staged)
        now = datetime.now(timezone.utc)
        valid_from = (now - timedelta(seconds=5)).strftime("%Y%m%d%H%M%SZ")
        valid_until = (now + timedelta(seconds=ttl)).strftime("%Y%m%d%H%M%SZ")
        run("openssl", "ca", "-batch", "-notext", "-rand_serial", "-config", "ca.cnf", "-extensions", "leaf",
            "-startdate", valid_from, "-enddate", valid_until, "-cert", str(authority / "ca.crt"),
            "-keyfile", str(authority / "ca.key"), "-in", "leaf.csr", "-out", "leaf.crt", cwd=staged)
        if not verify(staged / "leaf.crt", issuer, role):
            raise RuntimeError("Issued leaf failed client identity verification")
        bundle = (staged / "leaf.crt").read_bytes() + (staged / "leaf.key").read_bytes()
        audit("leaf-issued", role=role, issuer=issuer, leaf=digest(staged / "leaf.crt"), expires=valid_until)
        write(destination, bundle, 0o644)
    print(f"Issued {identity} with expiry {valid_until}.")


def needs_renewal(role, issuer, ttl, renew_before):
    path = client_file(role)
    if not path.is_file() or not verify(path, issuer, role):
        return True
    remaining = expires_at(path) - time.time()
    return remaining <= renew_before or remaining > ttl or digest(path) in REVOKED.read_text().splitlines()


def bootstrap(ttl):
    (PKI / "issuers").mkdir(exist_ok=True)
    if not STATE.exists():
        issuer = create_issuer(legacy=(PKI / "ca.crt").exists())
        save_state({"active": issuer})
    if not REVOKED.exists():
        write(REVOKED, b"", 0o644)
    state = read_state()
    sync_trust(state)
    for role in ROLES:
        if role not in state.get("suspended", []) and not client_file(role).exists():
            issue(role, state["active"], ttl)


def proxy_has_snapshot():
    for path, target in ((TRUST, "otel_ingest_ca"), (REVOKED, "otel_revoked_fingerprints")):
        mounted = run("docker", "compose", "exec", "-T", "otel-metrics", "cat", f"/run/secrets/{target}",
                      check=False)
        if mounted.returncode or mounted.stdout != path.read_bytes():
            return False
    return True


def apply_proxy():
    run("docker", "compose", "up", "-d", "--no-deps", "--no-build", "--force-recreate",
        "--wait", "--wait-timeout", "60", "otel-metrics", timeout=90)
    if not proxy_has_snapshot():
        raise RuntimeError("Proxy does not have the requested trust and revocation files. Retry the operation.")
    audit("proxy-updated")


def revoke(role):
    revoked = set(REVOKED.read_text().splitlines())
    signed = {digest(client_file(role))}
    # Include any still valid leaf left over from an earlier renewal.
    now = datetime.now(timezone.utc).strftime("%Y%m%d%H%M%SZ")
    for line in (PKI / "audit.jsonl").read_text().splitlines():
        entry = json.loads(line)
        if entry["event"] == "leaf-issued" and entry["role"] == role and entry["expires"] > now:
            signed.add(entry["leaf"])
    legacy = TLS / f"otel-{role}/tls.crt"
    if legacy.exists() and expires_at(legacy) > time.time():
        signed.add(digest(legacy))
    newly_revoked = signed - revoked
    if newly_revoked:
        write(REVOKED, ("\n".join(sorted(revoked | signed)) + "\n").encode(), 0o644)
        for leaf in sorted(newly_revoked):
            audit("leaf-revoked", role=role, leaf=leaf)
    print(f"Recorded revocation for otel-{role}.")

def operate(args):
    if args.command == "signer-path":
        print(issuer_dir(read_state()["active"]))
        return
    bootstrap(args.ttl)
    if args.command == "bootstrap":
        return
    state = read_state()
    suspended = state.get("suspended", [])
    if args.command in ("activate-ca", "retire-ca") and suspended:
        raise RuntimeError("Restore suspended clients before completing the CA rollover.")
    if args.command == "stage-ca":
        if state.get("previous"):
            raise RuntimeError("Retire the previous issuer before staging another one.")
        if not state.get("next"):
            state["next"] = create_issuer()
            save_state(state)
        sync_trust(state)
        apply_proxy()
        print("Both client authorities are trusted.")
    elif args.command == "activate-ca":
        successor = state.get("next")
        if not successor or not proxy_has_snapshot():
            raise RuntimeError("Stage and load the next issuer on the proxy first.")
        for role in ROLES:
            if needs_renewal(role, successor, args.ttl, args.renew_before):
                issue(role, successor, args.ttl)
        save_state({"active": successor, "previous": state["active"]})
        audit("issuer-activated", issuer=successor, previous=state["active"])
        print("The clients are issued by the new authority.")
    elif args.command == "retire-ca":
        if state.get("next"):
            raise RuntimeError("Activate the staged issuer first.")
        for role in ROLES:
            if needs_renewal(role, state["active"], args.ttl, args.renew_before):
                raise RuntimeError("Renew all active leaves before retiring the previous authority.")
        previous = state.get("previous")
        # Commit the desired trust before deployment. An interrupted retirement
        # can be retried without any command restoring the retired authority.
        save_state({"active": state["active"]})
        if previous:
            audit("issuer-removed-from-trust", issuer=previous)
        sync_trust(read_state())
        apply_proxy()
        print("The proxy trusts only the active authority.")
    elif args.command == "renew":
        if state.get("next"):
            print("Renewal deferred while a new authority is staged.")
            return
        roles = (args.role,) if args.role else ROLES
        for role in roles:
            if role in suspended:
                continue
            if needs_renewal(role, state["active"], args.ttl, args.renew_before):
                issue(role, state["active"], args.ttl)
    elif args.command == "revoke":
        if args.role not in suspended:
            state["suspended"] = sorted([*suspended, args.role])
            save_state(state)
            audit("role-suspended", role=args.role)
        revoke(args.role)
        apply_proxy()
    elif args.command == "restore":
        if args.role not in suspended:
            raise RuntimeError("Restore requires a suspended role and an active issuer.")
        # Confirm pending revocation is live before issuing replacement credentials.
        revoke(args.role)
        if not proxy_has_snapshot():
            apply_proxy()
        issue(args.role, state["active"], args.ttl)
        state["suspended"] = [role for role in suspended if role != args.role]
        save_state(state)
        audit("role-restored", role=args.role)
    elif args.command == "rotate":
        if args.role in suspended:
            raise RuntimeError("Use restore for suspended clients.")
        if state.get("next"):
            raise RuntimeError("Complete the staged activation before rotating leaves.")
        # Install the deny file before the replacement bundle; applying the proxy
        # then closes any connection made with the previously mounted files.
        revoke(args.role)
        issue(args.role, state["active"], args.ttl)
        apply_proxy()


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=("bootstrap", "renew", "watch", "rotate", "revoke",
                                           "stage-ca", "activate-ca", "retire-ca", "restore", "signer-path"))
    parser.add_argument("--role", choices=ROLES)
    parser.add_argument("--ttl", type=int, default=TTL, help="leaf lifetime in seconds")
    parser.add_argument("--renew-before", type=int, default=RENEW_BEFORE, help="renewal window in seconds")
    parser.add_argument("--interval", type=int, default=900, help="seconds between watch ticks")
    args = parser.parse_args()
    if not 0 <= args.renew_before < args.ttl <= TTL:
        parser.error("require 0 <= renew-before < ttl <= 86400")
    if args.command in ("revoke", "rotate", "restore") and not args.role:
        parser.error("--role is required")
    PKI.mkdir(parents=True, exist_ok=True)
    PKI.chmod(0o700)
    watch = args.command == "watch"
    if watch and not 0 < args.interval < args.renew_before:
        parser.error("watch requires 0 < interval < renew-before")
    if watch:
        args.command = "renew"
    while True:
        try:
            with (PKI / ".lock").open("a") as lock:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                operate(args)
        except (OSError, RuntimeError, subprocess.TimeoutExpired) as error:
            if not watch:
                raise
            message = str(error) if isinstance(error, RuntimeError) else type(error).__name__
            print(f"OTLP PKI renewal deferred: {message}", file=sys.stderr, flush=True)
        if not watch:
            return
        time.sleep(args.interval)


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, subprocess.TimeoutExpired) as error:
        if isinstance(error, RuntimeError):
            sys.exit(str(error))
        sys.exit(f"OTLP PKI operation failed ({type(error).__name__})")
