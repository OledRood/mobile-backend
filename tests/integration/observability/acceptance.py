#!/usr/bin/env python3
"""Observability checks on a dedicated local Compose project."""
import argparse
import os
import platform
import sys

sys.dont_write_bytecode = True
from observability import Checks
from runtime import Evidence, Stand
from signals import Failure, ROOT, origin


def arguments():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--project", required=True)
    p.add_argument("--compose-file", action="append", default=[])
    p.add_argument("--exercise", action="store_true")
    p.add_argument("--output", required=True, help="new evidence JSONL path")
    names = ("public-smoke", "provisioning", "trace-retry", "metrics", "worker-outage", "db-outage", "loki-outage")
    p.add_argument("--only", choices=names, action="append")
    endpoints = {
        "base-url": ("HTTPS_PORT", 8443), "prometheus": ("PROMETHEUS_PORT", 9097),
        "loki": ("LOKI_PORT", 3107), "tempo": ("TEMPO_PORT", 3207), "grafana": ("GRAFANA_PORT", 3007),
    }
    for name, (port_key, port) in endpoints.items():
        p.add_argument("--" + name, type=origin,
                       default=f'https://localhost:{os.environ.get(port_key, port)}')
    p.add_argument("--ca-file", default=os.environ.get("CA_FILE", str(ROOT / "secrets/ingress-tls/ca/ca.crt")))
    backend_tls = ROOT / "secrets/backend-tls"
    p.add_argument("--telemetry-ca", default=str(backend_tls / "ca/ca.crt"))
    p.add_argument("--telemetry-cert", default=str(backend_tls / "operator-observe/tls.crt"))
    p.add_argument("--telemetry-key", default=str(backend_tls / "operator-observe/tls.key"))
    for name, role in (("api", "api"), ("lb", "lb"), ("worker", "worker"), ("relay", "relay"), ("db", "postgres"),
                       ("collector", "otel-collector"), ("prom", "prometheus"), ("loki", "loki"),
                       ("tempo", "tempo"), ("grafana", "grafana")):
        p.add_argument("--" + name + "-service", default=role)
    p.add_argument("--db-user", default="messenger")
    p.add_argument("--db-name", default="messenger")
    p.add_argument("--api-name", default="messenger-api")
    p.add_argument("--relay-name", default="messenger-relay")
    p.add_argument("--worker-name", default="messenger-worker")
    p.add_argument("--log-selector", default='{service_name=~"messenger-api|messenger-relay|messenger-worker"}')
    p.add_argument("--grafana-password-file", default=str(ROOT / "secrets/grafana_admin_password"))
    p.add_argument("--queue", default="image.jobs")
    p.add_argument("--lag-threshold", type=float, default=15)
    p.add_argument("--error-alert", default="HighAPIErrorRate")
    p.add_argument("--lag-alert", default="GrowingQueueLag")
    p.add_argument("--timeout", type=int, default=75)
    p.add_argument("--alert-timeout", type=int, default=110)
    p.add_argument("--loki-window", type=int, default=34)
    p.add_argument("--collector-config", default=str(ROOT / "infra/otel/collector.yaml"))
    for name, default in (
        ("dropped-query", 'sum({__name__=~"otelcol_exporter_(send_failed|enqueue_failed)_log_records(_total)?",exporter="otlphttp/loki"})'),
        ("queue-capacity-query", 'max(otelcol_exporter_queue_capacity{exporter="otlphttp/loki"})'),
        ("queue-size-query", 'max(otelcol_exporter_queue_size{exporter="otlphttp/loki"})'),
        ("rss-query", "max(otelcol_process_memory_rss)"),
    ):
        p.add_argument("--" + name, default=default)
    a = p.parse_args()
    if a.project == "mobile-backend":
        p.error("use a dedicated project instead of the default project")
    if not 10 <= a.timeout <= 300 or not 20 <= a.alert_timeout <= 300 or not 10 <= a.loki_window <= 180:
        p.error("invalid observation budget")
    return a


def main():
    args = arguments()
    e = Evidence(args.output)
    result = []
    try:
        stand = Stand(args, e)
        checks = Checks(args, stand)
        e.event("environment", project=args.project, api=args.base_url, prometheus=args.prometheus,
                loki=args.loki, tempo=args.tempo, grafana=args.grafana, python=platform.python_version(),
                cpu_count=os.cpu_count(), architecture=platform.machine(), alert_timeout_s=args.alert_timeout,
                loki_window_s=args.loki_window)
        cases = {
            "public-smoke": stand.public_smoke, "provisioning": checks.provisioning,
            "trace-retry": checks.retry_trace, "metrics": checks.metrics, "worker-outage": checks.lag_incident,
            "db-outage": checks.db_incident, "loki-outage": checks.loki_outage,
        }
        selected = list(dict.fromkeys(args.only)) if args.only else list(cases)
        scoped = e.case("scoped-compose", stand.verify_scope)
        result.append(scoped)
        if scoped == "PASS":
            result.append(e.case("backend-readiness", checks.backend_readiness))
            for name in selected:
                result.append(e.case(name, cases[name]))
        e.event("summary", **{k: result.count(k) for k in ("PASS", "FAIL", "PENDING")})
        return 1 if "FAIL" in result else (2 if "PENDING" in result else 0)
    finally:
        e.out.close()


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (Failure, ValueError, OSError) as exc:
        print("FAIL:", str(exc) if isinstance(exc, Failure) else type(exc).__name__, file=sys.stderr)
        raise SystemExit(1) from None
