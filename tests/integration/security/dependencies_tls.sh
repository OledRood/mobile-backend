#!/bin/sh
set -eu
cd "$(dirname "$0")/../../.."

docker compose run --rm --no-deps --entrypoint /bin/sh postgres-access -ec '
    export PGDATABASE=messenger PGHOST=postgres PGUSER=messenger_worker
    export PGSSLROOTCERT=/run/secrets/backend_ca PGSSLMODE=verify-full
    export PGPASSWORD=$(cat /run/secrets/postgres_worker_password)
    test "$(psql -XAt -c "select ssl from pg_stat_ssl where pid=pg_backend_pid()")" = t
    ! psql -X -c "select password_hash from users limit 0"
    ! PGSSLMODE=disable psql -X -c "select 1"
    ! PGHOST=foreign.invalid PGHOSTADDR=$(getent ahostsv4 postgres | awk "NR==1 {print \$1}") psql -X -c "select 1"
'
echo 'PASS: PostgreSQL verifies TLS and denies plaintext, wrong hostname and worker access to user credentials'

docker compose exec -T redis sh -ec '
    if redis-cli -h redis ping 2>/dev/null | grep -qx PONG; then exit 1; fi
    unauthenticated=$(redis-cli --tls --cacert /run/secrets/backend_ca -h redis ping)
    printf "%s\n" "$unauthenticated" | grep -q NOAUTH
    export REDISCLI_AUTH=$(cat /run/secrets/redis_password)
    probe() { redis-cli --tls --cacert /run/secrets/backend_ca --user messenger -h redis "$@"; }
    test "$(probe ping)" = PONG
    probe GET outside:lab-check | grep -q NOPERM
    probe CONFIG GET port | grep -q NOPERM
'
echo 'PASS: Redis requires TLS and authentication and restricts keys and commands'

sh tests/integration/security/broker_mtls.sh

docker compose run --rm --no-deps --entrypoint /bin/sh s3-init -ec '
    /usr/bin/rc alias set worker "$S3_ENDPOINT" "$(cat /run/secrets/s3_worker_access_key_id)" \
        "$(cat /run/secrets/s3_worker_secret_access_key)" --bucket-lookup path --region "$S3_REGION" >/dev/null
    object="worker/$S3_BUCKET/staging/.test-denied-write-$$"
    if printf "synthetic TLS fixture\n" | /usr/bin/rc pipe "$object" >/tmp/acl-result 2>&1; then
        exit 1
    fi
    grep -Eiq "Access.?Denied|403" /tmp/acl-result
'
echo 'PASS: RustFS worker is denied writes to the staging prefix'

sh tests/integration/security/otel_mtls.sh
sh tests/integration/security/telemetry_tls.sh

PYTHONPATH=tests:tests/integration/observability python3 - <<'PY'
import base64
import json
import os
from pathlib import Path
import ssl
import time
import urllib.error
from urllib.parse import urlencode
import urllib.request
import uuid

from client import Client, check
from signals import child_of, trace_nodes

directory = Path("secrets/backend-tls")
ca = directory / "ca/ca.crt"
operator = ssl.create_default_context(cafile=str(ca))
operator.load_cert_chain(directory / "operator-observe/tls.crt", directory / "operator-observe/tls.key")
base = {
    name: "https://localhost:" + os.environ.get(env, default)
    for name, env, default in (
        ("prometheus", "PROMETHEUS_PORT", "9097"),
        ("loki", "LOKI_PORT", "3107"),
        ("tempo", "TEMPO_PORT", "3207"),
        ("grafana", "GRAFANA_PORT", "3007"),
    )
}
app = Client(os.environ.get("BASE_URL"), os.environ.get("CA_FILE", "secrets/ingress-tls/ca/ca.crt"))
actor = app.user("tlsprobe")
trace = uuid.uuid4().hex
chat = app.call("POST", "/api/v1/chats", 201, actor=actor, schema="Chat",
                body={"title": "Synthetic TLS audit", "member_ids": [actor["id"]]})["json"]
attachment = app.call("POST", f"/api/v1/chats/{chat['id']}/attachments?filename=sample.png", 202,
                      actor=actor, raw=Path("tests/fixtures/sample.png").read_bytes(),
                      schema="Attachment", headers={
                          "Content-Type": "image/png", "traceparent": f"00-{trace}-0123456789abcdef-01",
                      })["json"]
app.wait_ready(actor, attachment)


def fetch(service, path, context=operator, headers=None):
    request = urllib.request.Request(base[service] + path, headers=headers or {})
    with urllib.request.urlopen(request, context=context, timeout=4) as response:
        return response.read()


def wait_for(probe, description):
    deadline = time.monotonic() + 40
    while time.monotonic() < deadline:
        try:
            if probe():
                print("PASS: " + description)
                return
        except (urllib.error.URLError, TimeoutError, ValueError):
            pass
        time.sleep(0.5)
    raise AssertionError(description + " did not become available")


query = "/api/v1/query?" + urlencode({"query": "messenger_http_requests_total"})
logs = "/loki/api/v1/query_range?" + urlencode({
    "query": '{service_name="messenger-api"} |= "' + trace + '"',
})
wait_for(lambda: json.loads(fetch("prometheus", query))["data"]["result"], "application metrics over TLS")
job_query = "/api/v1/query?" + urlencode({"query": 'messenger_jobs_total{service_name="messenger-worker"}'})
wait_for(lambda: json.loads(fetch("prometheus", job_query))["data"]["result"], "worker job metrics over TLS")
wait_for(lambda: json.loads(fetch("loki", logs))["data"]["result"], "matching log over TLS")
def upload_trace():
    nodes = trace_nodes(json.loads(fetch("tempo", "/api/traces/" + trace)), trace)
    api = [s for s in nodes.values() if s["kind"] == "2"
           and s["resource"].get("service.name") == "messenger-api"]
    relay = [s for s in nodes.values() if s["name"] == "rabbitmq.publish"
             and s["resource"].get("service.name") == "messenger-relay"]
    worker = [s for s in nodes.values() if s["name"] == "attachment.process"
              and s["resource"].get("service.name") == "messenger-worker"]
    return any(child_of(w, r, nodes) and child_of(r, a, nodes) for a in api for r in relay for w in worker)


wait_for(upload_trace, "one upload trace links API, relay and worker over TLS")
worker_logs = "/loki/api/v1/query_range?" + urlencode({
    "query": '{service_name="messenger-worker"} |= "' + trace + '"',
})
wait_for(lambda: json.loads(fetch("loki", worker_logs))["data"]["result"], "matching worker log over TLS")

grafana = ssl.create_default_context(cafile=str(ca))
password = Path("secrets/grafana_admin_password").read_text().strip()
headers = {"Authorization": "Basic " + base64.b64encode(("admin:" + password).encode()).decode()}
wait_for(lambda: json.loads(fetch("grafana", "/api/dashboards/uid/mobile-backend-messenger", context=grafana,
                                  headers=headers))["dashboard"]["uid"] == "mobile-backend-messenger",
         "Grafana loaded the messenger dashboard from provisioning")
wait_for(lambda: json.loads(fetch("grafana", "/api/datasources/proxy/uid/lab-prometheus" + query,
                                  context=grafana, headers=headers))["data"]["result"],
         "Grafana reads Prometheus over mTLS")
wait_for(lambda: json.loads(fetch("grafana", "/api/datasources/proxy/uid/lab-loki" + logs,
                                  context=grafana, headers=headers))["data"]["result"],
         "Grafana reads Loki over mTLS")
wait_for(lambda: fetch("grafana", "/api/datasources/proxy/uid/lab-tempo/api/traces/" + trace,
                       context=grafana, headers=headers),
         "Grafana reads Tempo over mTLS")
try:
    fetch("grafana", "/api/datasources", context=grafana)
except urllib.error.HTTPError as error:
    check(error.code == 401, "Grafana should require authentication for data sources")
    error.close()
else:
    raise AssertionError("Grafana allows anonymous data source access")
print("PASS: operator can query Grafana with credentials, anonymous requests receive 401")
PY
