#!/usr/bin/env python3
"""Measure short-lived OTLP client credentials on a disposable Compose stand."""
import argparse
from collections import Counter
from contextlib import contextmanager
import http.client
import json
import math
import os
from pathlib import Path
import shutil
import socket
import ssl
import subprocess
import sys
import tempfile
import threading
import time

ROOT = Path(__file__).resolve().parents[3]
sys.path[:0] = [str(ROOT / "scripts"), str(ROOT / "tests")]
from client import Client
from otel_pki import PKI, TLS, client_file, digest, expires_at, read_state

CA = TLS / "ca/ca.crt"
FOREIGN = ROOT / "secrets/ingress-tls/ca/ca.crt"
WORKER = client_file("worker")
SNI = "otel-collector"


class LocalTLS(http.client.HTTPSConnection):
    def __init__(self, port, ctx, hostname):
        super().__init__(hostname, port, context=ctx, timeout=3)
        self.context = ctx

    def connect(self):
        raw = socket.create_connection(("127.0.0.1", self.port), timeout=self.timeout)
        try:
            self.sock = self.context.wrap_socket(raw, server_hostname=self.host)
        except BaseException:
            raw.close()
            raise


def send(port, credential, ca=CA, hostname=SNI):
    ctx = ssl.create_default_context(cafile=str(ca))
    # With TLS 1.2 a rejected client certificate is reported during the handshake.
    ctx.maximum_version = ssl.TLSVersion.TLSv1_2
    if credential is not None:
        ctx.load_cert_chain(credential)
    connection = LocalTLS(port, ctx, hostname)
    try:
        payload = {"resourceLogs": [{"scopeLogs": [{"logRecords": [{
            "timeUnixNano": str(time.time_ns()), "severityText": "INFO",
            "body": {"stringValue": "Synthetic PKI lifecycle measurement"},
        }]}]}]}
        connection.request("POST", "/v1/logs", json.dumps(payload).encode(),
                           headers={"Content-Type": "application/json"})
        response = connection.getresponse()
        response.read()
        return response.status
    finally:
        connection.close()


def outcome(send_request):
    try:
        code = send_request()
        return "ok" if code == 200 else f"http_{code}"
    except ssl.SSLCertVerificationError:
        return "server_verification"
    except ssl.SSLError as error:
        if "CERTIFICATE_EXPIRED" in (error.reason or ""):
            return "expired"
        return "tls_rejected"
    except (OSError, http.client.HTTPException):
        return "connection_error"


def wait_for(probe, description, timeout=25):
    finish = time.monotonic() + timeout
    while time.monotonic() < finish:
        if probe():
            return
        time.sleep(0.2)
    raise AssertionError(description)


def plain_http(port):
    connection = http.client.HTTPConnection("127.0.0.1", port, timeout=3)
    try:
        connection.request("POST", "/v1/logs", b"{}", headers={"Content-Type": "application/json"})
        return 200 <= connection.getresponse().status < 300
    except (OSError, http.client.HTTPException):
        return False
    finally:
        connection.close()


def operator(command, *args):
    subprocess.run([sys.executable, str(ROOT / "scripts/otel_pki.py"), command, *args],
                   cwd=ROOT, check=True, timeout=105)


@contextmanager
def renewal_watch(*args):
    watcher = subprocess.Popen(
        [sys.executable, str(ROOT / "scripts/otel_pki.py"), "watch", "--interval", "2", *args],
        cwd=ROOT, stdout=subprocess.DEVNULL,
    )
    try:
        yield
    finally:
        watcher.terminate()
        watcher.wait(timeout=10)


def application_containers():
    ids = subprocess.check_output(
        ["docker", "compose", "ps", "-q", "api", "relay", "worker"], cwd=ROOT, text=True,
    ).splitlines()
    assert len(ids) == 4, "expected two API replicas, relay and worker"
    return sorted(ids)


class Load:
    def __init__(self, port, api, actor, chat):
        self.port = port
        self.api = api
        self.actor = actor
        self.chat = chat
        self.phase = "baseline"
        self.origin = time.monotonic()
        self.stopped = threading.Event()
        self.samples = {"otlp": [], "api": []}
        self.threads = [
            threading.Thread(target=self.sample, args=("otlp", 0.25, self.otlp)),
            threading.Thread(target=self.sample, args=("api", 0.5, self.write_message)),
        ]

    def __enter__(self):
        for thread in self.threads:
            thread.start()
        return self

    def __exit__(self, *_):
        self.stopped.set()
        for thread in self.threads:
            thread.join()

    def otlp(self):
        return outcome(lambda: send(self.port, WORKER))

    def write_message(self):
        try:
            self.api.message(self.actor, self.chat, "Synthetic PKI lifecycle measurement")
            return "ok"
        except (ValueError, AssertionError, OSError):
            return "request_error"

    def sample(self, stream, interval, operation):
        while not self.stopped.is_set():
            phase = self.phase
            started = time.monotonic()
            result = operation()
            completed = time.monotonic()
            self.samples[stream].append({
                "phase": phase, "result": result,
                "at_ms": round(1000 * (completed - self.origin)),
                "latency_ms": round(1000 * (completed - started), 2),
            })
            self.stopped.wait(max(0, interval - (completed - started)))

    def measure(self, stream):
        rows = self.samples[stream]
        groups = {}
        failure = None
        outage_ms = []
        for sample in rows:
            stats = groups.setdefault(sample["phase"], {"outcomes": Counter(), "latencies": []})
            stats["outcomes"][sample["result"]] += 1
            if sample["result"] == "ok":
                stats["latencies"].append(sample["latency_ms"])
                if failure is not None:
                    outage_ms.append(sample["at_ms"] - failure)
                    failure = None
            elif failure is None:
                failure = sample["at_ms"]
        for stats in groups.values():
            values = sorted(stats.pop("latencies"))
            stats["p95_success_ms"] = values[math.ceil(0.95 * len(values)) - 1] if values else None
        return {"phases": groups, "failure_to_success_ms": outage_ms, "samples": rows}


def run(args, scratch):
    port = args.port
    api = Client(os.environ.get("BASE_URL"), os.environ.get("CA_FILE"))
    actor = api.user("pki")
    chat = api.call("POST", "/api/v1/chats", 201, actor=actor, schema="Chat",
                    body={"title": "Synthetic PKI exercise", "member_ids": [actor["id"]]})["json"]
    initial = application_containers()
    original = scratch / "original.pem"
    shutil.copyfile(WORKER, original)

    def verify_transport():
        assert outcome(lambda: send(port, None)) == "tls_rejected"
        assert outcome(lambda: send(port, WORKER, ca=FOREIGN)) == "server_verification"
        assert outcome(lambda: send(port, WORKER, hostname="other.invalid")) == "server_verification"
        assert not plain_http(port), "plaintext reached the protected collector port"

    verify_transport()
    assert send(port, WORKER) == 200
    audit_start = len((PKI / "audit.jsonl").read_text().splitlines())
    with Load(port, api, actor, chat) as load:
        time.sleep(2)

        load.phase = "scheduled_renewal"
        short = ("--role", "worker", "--ttl", "30", "--renew-before", "18")
        operator("renew", *short)
        early = digest(WORKER)
        deadline = expires_at(WORKER)
        with renewal_watch(*short):
            wait_for(lambda: digest(WORKER) != early, "periodic renewal did not replace the leaf")
            assert time.time() < deadline, "renewal must replace the leaf before expiry"
        assert send(port, WORKER) == 200
        print("PASS: scheduled renewal served a new leaf before the preceding one expired", flush=True)

        load.phase = "expiry"
        expiry = int(expires_at(WORKER))
        wait_for(lambda: time.time() > expiry, "short test leaf did not expire", timeout=40)
        wait_for(lambda: outcome(lambda: send(port, WORKER)) == "expired", "expired leaf must fail verification")
        wait_for(lambda: sum(row["result"] == "expired" for row in load.samples["otlp"]) >= 2,
                 "workload must observe actual expiry")
        load.phase = "expiry_recovery"
        operator("renew", "--role", "worker")
        wait_for(lambda: outcome(lambda: send(port, WORKER)) == "ok", "expired worker did not recover")
        print("PASS: expiry interrupted encrypted ingestion and renewal restored it", flush=True)

        load.phase = "revocation"
        revoked = scratch / "revoked.pem"
        shutil.copyfile(WORKER, revoked)
        operator("revoke", "--role", "worker")
        wait_for(lambda: outcome(lambda: send(port, WORKER)) == "http_403", "revoked leaf was not denied")
        operator("renew", "--role", "worker")
        assert digest(WORKER) == digest(revoked), "scheduled renewal restored a suspended identity"
        time.sleep(1)
        load.phase = "revocation_recovery"
        operator("restore", "--role", "worker")
        wait_for(lambda: outcome(lambda: send(port, WORKER)) == "ok", "restored identity was not accepted")
        assert send(port, revoked) == 403
        assert send(port, original) == 403, "revocation must cover the previously issued unexpired leaf"
        print("PASS: revoked leaves remain denied after explicit restoration", flush=True)

        load.phase = "ca_stage"
        previous = scratch / "previous-issuer.pem"
        shutil.copyfile(WORKER, previous)
        previous_ca = read_state()["active"]
        operator("stage-ca")
        assert send(port, previous) == 200
        load.phase = "ca_activation"
        operator("activate-ca")
        active_ca = read_state()["active"]
        assert active_ca != previous_ca
        assert digest(previous) != digest(WORKER)
        assert send(port, previous) == 200 and send(port, WORKER) == 200

        load.phase = "ca_retirement"
        operator("retire-ca")
        wait_for(lambda: outcome(lambda: send(port, WORKER)) == "ok", "active leaf failed after CA retirement")
        assert outcome(lambda: send(port, previous)) == "tls_rejected"
        assert not read_state().get("previous")
        verify_transport()
        assert application_containers() == initial, "application containers changed during the experiment"
        print("PASS: CA overlap accepted both chains and retirement rejected the earlier CA", flush=True)
        load.phase = "after_rollover"
        time.sleep(3)

    audit_lines = (PKI / "audit.jsonl").read_text().splitlines()[audit_start:]
    events = [json.loads(line)["event"] for line in audit_lines]
    result = {
        "workload": {"otlp_attempts_per_second": 4, "api_writes_per_second": 2},
        "duration_ms": round(1000 * (time.monotonic() - load.origin)),
        "previous_ca_sha256": previous_ca,
        "active_ca_sha256": active_ca,
        "application_containers_unchanged": True,
        "negatives": {"expired_leaf": "certificate expired", "revoked_leaf": 403,
                      "retired_ca": "tls rejected", "plaintext": "denied",
                      "missing_client_cert": "denied", "wrong_server_ca": "denied", "wrong_server_san": "denied"},
        "audit_events": dict(Counter(events)),
        "otlp": load.measure("otlp"), "api": load.measure("api"),
    }
    with args.output.open("x") as output:
        json.dump(result, output, indent=2)
        output.write("\n")


if __name__ == "__main__":
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", type=int, default=int(os.environ.get("PKI_PROBE_PORT", "24318")))
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    if args.output.exists() or not args.output.parent.is_dir():
        parser.error("--output must be a new file in an existing directory")
    if os.environ.get("COMPOSE_PROJECT_NAME") in (None, "", "mobile-backend"):
        parser.error("Use a disposable Compose project with its own certificates and distinct COMPOSE_PROJECT_NAME")
    with tempfile.TemporaryDirectory() as tmp:
        run(args, Path(tmp))
