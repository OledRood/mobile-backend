"""Scoped Docker commands and fault fixtures for telemetry checks."""
from contextlib import contextmanager
import json
from pathlib import Path
import re
import subprocess
import sys
import time
import uuid

from signals import Failure, ROOT, Unavailable, check, wait


class Pending(Exception):
    pass


class Evidence:
    def __init__(self, path):
        self.out = Path(path).open("x", encoding="utf-8", buffering=1)
        self.started = time.monotonic()
        self.phase = "startup"

    def event(self, event_name, **fields):
        self.out.write(json.dumps({"event": event_name, "phase": self.phase,
                                   "t_s": round(time.monotonic() - self.started, 6), **fields},
                                  ensure_ascii=False, allow_nan=False) + "\n")

    def case(self, name, run):
        self.phase = name
        print(f"RUN: {name}", flush=True)
        started = time.monotonic()
        try:
            run()
            status, reason = "PASS", ""
        except Pending as exc:
            status, reason = "PENDING", str(exc)
        except (Failure, OSError, ValueError, KeyError, TypeError, subprocess.TimeoutExpired) as exc:
            status = "FAIL"
            reason = str(exc) if isinstance(exc, Failure) else type(exc).__name__
        self.event("result", status=status, reason=reason, elapsed_s=time.monotonic() - started)
        print(f"{status}: {name}" + (f" — {reason}" if reason else ""), flush=True)
        return status


class Stand:
    def __init__(self, args, evidence):
        self.a, self.e = args, evidence
        self.prefix = ["docker", "compose", "-p", args.project]
        for file in args.compose_file:
            self.prefix.extend(("-f", str(Path(file).resolve())))

    def exec(self, argv, label, *, timeout=25, input_data=None):
        try:
            result = subprocess.run(argv, cwd=ROOT, input=input_data, stdout=subprocess.PIPE,
                                    stderr=subprocess.PIPE, timeout=timeout)
        except (OSError, subprocess.TimeoutExpired) as exc:
            raise Failure(f"{label}: {type(exc).__name__}") from None
        check(result.returncode == 0, f"{label}: exit {result.returncode}")
        return result.stdout

    def compose(self, *args, label=None, timeout=25):
        return self.exec(self.prefix + list(args), label or "compose " + args[0], timeout=timeout)

    def ids(self, service, running=False):
        return self.compose("ps", *([] if running else ["-a"]), "-q", service).decode().split()

    def one(self, service):
        ids = self.ids(service)
        check(len(ids) == 1, f"expected one {service} container in this project")
        return ids[0]

    def state(self, cid):
        fmt = ("{{.Id}}\t{{.Config.Image}}\t{{.State.Status}}\t{{.State.StartedAt}}\t"
               "{{.RestartCount}}\t{{.State.OOMKilled}}\t{{.HostConfig.Memory}}\t"
               "{{.HostConfig.NanoCpus}}\t{{json .NetworkSettings.Ports}}")
        fields = self.exec(["docker", "inspect", "-f", fmt, cid], "inspect controlled container").decode().strip().split("\t")
        return {"id": fields[0], "image": fields[1], "status": fields[2], "started_at": fields[3],
                "restarts": int(fields[4]), "oom": fields[5] == "true", "memory": int(fields[6]),
                "cpu_nanos": int(fields[7]), "ports": json.loads(fields[8])}

    def verify_scope(self):
        if not self.a.exercise:
            raise Pending("faults require --exercise and a disposable Compose project")
        roles = [self.a.api_service, self.a.lb_service, self.a.worker_service, self.a.relay_service, self.a.db_service,
                 self.a.loki_service, self.a.collector_service, self.a.tempo_service,
                 self.a.prom_service, self.a.grafana_service]
        try:
            engine = self.exec(["docker", "info", "-f", "{{.ServerVersion}} {{.NCPU}} {{.MemTotal}}"],
                               "read Docker engine profile").decode().strip().split()
            configured = self.compose("config", "--services").decode().split()
        except Failure as exc:
            raise Pending(f"Compose is unavailable: {exc}") from None
        if not set(roles) <= set(configured):
            raise Pending("one or more app/telemetry services are missing")
        api_ids = self.ids(self.a.api_service, running=True)
        if not api_ids and not self.ids(self.a.lb_service):
            raise Pending("this isolated project is not running")
        api = [self.state(cid) for cid in api_ids]
        check(len(api) >= 2, "fewer than two running API replicas")
        check(all(not any((row["ports"] or {}).values()) for row in api), "API listener is published directly")
        states = {}
        for svc, url in [(self.a.lb_service, self.a.base_url), (self.a.prom_service, self.a.prometheus),
                         (self.a.loki_service, self.a.loki), (self.a.tempo_service, self.a.tempo),
                         (self.a.grafana_service, self.a.grafana)]:
            from urllib.parse import urlsplit
            parts = urlsplit(url)
            port = parts.port or (443 if parts.scheme == "https" else 80)
            row = self.state(self.one(svc))
            check(row["status"] == "running" and any(
                int(binding["HostPort"]) == port for group in (row["ports"] or {}).values() for binding in group or []
            ), f"{svc} is not the local Compose service serving the selected port")
            states[svc] = row
        self.e.event("scoped_topology", states=states, api=api, docker_version=engine[0],
                     docker_cpus=int(engine[1]), docker_ram_bytes=int(engine[2]))

    def stop(self, service):
        cid = self.one(service)
        self.exec(["docker", "stop", "--time", "5", cid], "stop " + service, timeout=20)
        row = self.state(cid)
        check(row["status"] == "exited", f"{service} did not stop")
        self.e.event("container_stopped", service=service, state=row)
        return cid

    def start(self, cid, service):
        self.exec(["docker", "start", cid], "start " + service, timeout=35)
        row = self.state(cid)
        check(row["status"] == "running", f"{service} did not restart")
        self.e.event("container_started", service=service, state=row)

    @contextmanager
    def stopped(self, service):
        cid = self.one(service)
        try:
            self.stop(service)
            yield cid
        finally:
            self.start(cid, service)

    def storage_network(self, worker, attach):
        network = self.a.project + "_test_observability_storage"
        net = self.exec(["docker", "inspect", "-f", "{{json .NetworkSettings.Networks}}", worker],
                        "worker storage network state")
        attached = network in json.loads(net)
        if attach and not attached:
            self.exec(["docker", "network", "connect", "--alias", self.a.worker_service, network, worker],
                      "restore worker storage network")
        if not attach:
            check(attached, "worker is not on the test-only storage network")
            self.exec(["docker", "network", "disconnect", network, worker], "isolate worker from S3")
        self.e.event("worker_storage_network", attached=attach)

    def psql(self, argv=()):
        return self.prefix + ["exec", "-T", self.a.db_service, "psql", "-X", "-At", "-v", "ON_ERROR_STOP=1",
                              "-U", self.a.db_user, "-d", self.a.db_name] + list(argv)

    def sql(self, query):
        return self.exec(self.psql(("-c", query)), "read controlled database fixture", timeout=8).decode().strip()

    def attachment_attempts(self, attachment):
        aid = str(uuid.UUID(attachment))
        res = self.sql(f"""SELECT COALESCE(json_agg(json_build_object(
            'job', j.id, 'attempt', x.attempt, 'outcome', x.outcome, 'error', x.error_code)
            ORDER BY x.attempt), '[]') FROM attachment_attempts x
            JOIN attachment_jobs j ON j.id=x.job_id WHERE j.attachment_id='{aid}'""")
        return json.loads(res)

    def outbox_carrier(self, attachment):
        aid = str(uuid.UUID(attachment))
        return json.loads(self.sql(f"""SELECT COALESCE(json_agg(json_build_object(
            'attempt', o.payload->>'attempt', 'traceparent', o.payload->>'traceparent',
            'tracestate', o.payload->>'tracestate') ORDER BY o.created_at), '[]')
            FROM outbox o JOIN attachment_jobs j ON j.id=o.job_id WHERE j.attachment_id='{aid}'"""))

    @contextmanager
    def blocked_database_read(self):
        table = "public.users"
        tag = "test_read_block_" + uuid.uuid4().hex
        # The backend timeout also releases the lock if this test process dies.
        keep = self.a.alert_timeout + 20
        command = self.psql(("-c", f"SET application_name='{tag}'; BEGIN; LOCK TABLE {table} IN ACCESS EXCLUSIVE MODE; "
                                  f"SELECT pg_sleep({keep}); ROLLBACK;"))
        with subprocess.Popen(command, cwd=ROOT, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as proc:
            try:
                seen = wait(lambda: self.sql(f"""SELECT s.pid FROM pg_stat_activity s JOIN pg_locks l ON l.pid=s.pid
                    WHERE s.application_name='{tag}' AND l.relation='{table}'::regclass
                      AND l.mode='AccessExclusiveLock' AND l.granted"""),
                    15, "failed to acquire fixture lock")
                check(re.fullmatch(r"[0-9]+", seen) is not None, "expected one fixture lock holder")
                self.e.event("db_lock_acquired", mode="AccessExclusiveLock", table=table, pid=int(seen))
                yield
            finally:
                try:
                    self.sql(f"SELECT pg_cancel_backend(pid) FROM pg_stat_activity WHERE application_name='{tag}'")
                    proc.wait(timeout=12)
                except (Failure, subprocess.TimeoutExpired):
                    proc.terminate()
                    proc.wait(timeout=8)
                    raise Failure("could not verify release of fixture lock") from None
                self.e.event("db_lock_released", table=table)

    def public_smoke(self):
        self.exec(["make", "check", "PYTHON=" + sys.executable], "make check")
        output = self.exec(["make", "test", "BASE_URL=" + self.a.base_url, "CA_FILE=" + self.a.ca_file,
                            "PYTHON=" + sys.executable],
                           "make test", timeout=120).decode().splitlines()
        safe = [line for line in output if line.startswith("PASS:")]
        check(safe, "expected PASS lines from the public smoke")
        self.e.event("public_smoke", commands=["make check", "make test"], lines=safe)
