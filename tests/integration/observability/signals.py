"""Read-only probes for Prometheus, Tempo and Loki. Bodies remain in memory."""
import base64
import binascii
import json
import math
from pathlib import Path
import re
import sys
import time
from urllib.error import HTTPError
from urllib.parse import urlencode, urlsplit
from urllib.request import Request

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests"))
from client import Client, Failure, NoRedirect, check
from urllib.request import HTTPSHandler, build_opener


class Unavailable(Failure):
    """Transport error or non-success from a queried backend."""


def origin(value):
    parts = urlsplit(value)
    if parts.scheme not in ("http", "https") or not parts.hostname or parts.username or parts.password or parts.query or parts.fragment or parts.path not in ("", "/"):
        raise ValueError("backend URLs must be HTTP(S) origins without credentials")
    return value.rstrip("/")


class Endpoint:
    def __init__(self, name, base, headers=None, *, context):
        self.name = name
        self.base = origin(base)
        self.headers = {"Accept": "application/json", **(headers or {})}
        self.opener = build_opener(NoRedirect(), HTTPSHandler(context=context))

    def get(self, path, params=None, *, absent=None, raw=False):
        url = self.base + path + ("?" + urlencode(params, doseq=True) if params else "")
        try:
            with self.opener.open(Request(url, headers=self.headers), timeout=5) as response:
                data = response.read(16 * 1024 * 1024 + 1)
        except HTTPError as exc:
            with exc:
                if exc.code == absent:
                    return None
                raise Unavailable(f"{self.name} {path}: HTTP {exc.code}") from None
        except (OSError, TimeoutError):
            raise Unavailable(f"{self.name} {path}: connection failure") from None
        check(len(data) <= 16 * 1024 * 1024, f"{self.name}: response exceeded capture budget")
        if raw:
            return data
        try:
            return json.loads(data)
        except (ValueError, UnicodeError):
            raise Failure(f"{self.name} {path}: invalid JSON") from None


def wait(predicate, seconds, reason, interval=0.5):
    end = time.monotonic() + seconds
    last = None
    while time.monotonic() < end:
        try:
            result = predicate()
        except Unavailable as exc:
            last = str(exc)
        else:
            if result and time.monotonic() <= end:
                return result
        time.sleep(interval)
    raise Failure(reason + (f" ({last})" if last else ""))


class Prometheus:
    def __init__(self, endpoint):
        self.http = endpoint

    def read(self, name, params):
        result = self.http.get("/api/v1/" + name, params)
        check(result.get("status") == "success" and "data" in result, "Prometheus query failed")
        return result["data"]

    def query(self, expr, at=None):
        params = {"query": expr}
        if at is not None:
            params["time"] = str(at)
        data = self.read("query", params)
        check(data["resultType"] == "vector", "instant query did not return a vector")
        values = []
        for row in data["result"]:
            val = float(row["value"][1])
            values.append({"labels": row["metric"], "value": val if math.isfinite(val) else None,
                           "timestamp": row["value"][0]})
        return values

    def scalar(self, expr, *, allow_empty=False, at=None):
        rows = self.query(expr, at)
        if not rows and allow_empty:
            return None
        check(len(rows) == 1 and rows[0]["value"] is not None, "Prometheus expression has no finite scalar sample")
        return rows[0]["value"]

    def alert(self, name):
        groups = self.read("rules", {"type": "alert"})["groups"]
        candidates = [(g, r) for g in groups for r in g["rules"] if r["name"] == name]
        check(len(candidates) == 1, f"expected exactly one rule named {name}")
        group, rule = candidates[0]
        if rule["health"] == "unknown":
            raise Unavailable(f"Prometheus rule {name} has not been evaluated")
        check(rule["health"] == "ok", f"Prometheus rule {name} is unhealthy")
        return {"name": name, "state": rule["state"], "expr": rule["query"], "for_s": rule["duration"],
                "interval_s": group["interval"], "annotations": rule.get("annotations", {}),
                "instances": [{"state": a["state"], "active_at": a["activeAt"], "value": a["value"]}
                              for a in rule.get("alerts", [])]}


FORBIDDEN_FIELDS = {
    "authorization", "http_request_header_authorization", "http_response_header_set_cookie",
    "password", "password_hash", "session_token", "access_token", "private_key",
    "signed_url", "presigned_url", "db_connection_string",
    "http_request_body", "http_response_body", "message_body", "image_bytes",
}


def norm_key(value):
    return re.sub(r"[.-]", "_", value.lower())


class Privacy:
    def __init__(self):
        self.markers = {}

    def add(self, label, value):
        self.markers[label] = value

    def check(self, data, source):
        """Never print a value that caused a privacy assertion to fail."""
        encoded = json.dumps(data, ensure_ascii=False)
        found = sorted(label for label, value in self.markers.items() if value and value in encoded)
        check(not found, f"{source} contains privacy canary classes: " + ", ".join(found))

        def walk(node):
            if isinstance(node, dict):
                # OTLP uses attributes encoded as a list of key/value objects.
                if isinstance(node.get("key"), str) and "value" in node:
                    check(norm_key(node["key"]) not in FORBIDDEN_FIELDS,
                          f"{source} contains a forbidden telemetry field")
                for k, v in node.items():
                    check(norm_key(k) not in FORBIDDEN_FIELDS, f"{source} contains a forbidden telemetry field")
                    walk(v)
            elif isinstance(node, list):
                for value in node:
                    walk(value)

        walk(data)


def attribute_value(value):
    if not isinstance(value, dict):
        return value
    for k in ("stringValue", "intValue", "boolValue", "doubleValue"):
        if k in value:
            return value[k]
    return None


def attributes(item):
    return {r["key"]: attribute_value(r.get("value")) for r in item.get("attributes", [])}


def identifier(value, length):
    if not isinstance(value, str) or not value:
        return ""
    if re.fullmatch(f"[0-9a-fA-F]{{{2 * length}}}", value):
        return value.lower()
    try:
        decoded = base64.b64decode(value, validate=True)
    except (ValueError, binascii.Error):
        return ""
    return decoded.hex() if len(decoded) == length else ""


def trace_nodes(document, requested):
    kinds = {"SPAN_KIND_INTERNAL": "1", "SPAN_KIND_SERVER": "2", "SPAN_KIND_CLIENT": "3",
             "SPAN_KIND_PRODUCER": "4", "SPAN_KIND_CONSUMER": "5"}
    result = {}
    source = document.get("trace", document)
    for batch in source.get("batches", source.get("resourceSpans", [])):
        resource = attributes(batch.get("resource", {}))
        for scope in batch.get("scopeSpans", batch.get("instrumentationLibrarySpans", [])):
            for s in scope.get("spans", []):
                trace = identifier(s.get("traceId"), 16)
                sid = identifier(s.get("spanId"), 8)
                check(trace == requested and sid and sid not in result, "Tempo has invalid or duplicate span IDs")
                start = int(s.get("startTimeUnixNano", "0"))
                end = int(s.get("endTimeUnixNano", "0"))
                check(0 < start < end, "span has no positive observed duration")
                result[sid] = {
                    "id": sid, "parent": identifier(s.get("parentSpanId"), 8),
                    "kind": kinds.get(s.get("kind"), str(s.get("kind"))),
                    "name": s["name"], "status": str(s.get("status", {}).get("code", 0)),
                    "trace_state": s.get("traceState", ""),
                    "attrs": attributes(s), "resource": resource, "duration_ms": (end - start) / 1e6,
                }
    return result


def ancestors(span, nodes):
    visited = set()
    parent = span["parent"]
    while parent in nodes:
        check(parent not in visited, "cycle in trace parents")
        visited.add(parent)
        yield nodes[parent]
        parent = nodes[parent]["parent"]


def received_error(node):
    return node["status"] in ("2", "STATUS_CODE_ERROR", "ERROR")


def child_of(child, ancestor, nodes):
    return any(p["id"] == ancestor["id"] for p in ancestors(child, nodes))


def log_streams(endpoint, selector, started_ns):
    limit = 5000
    result = endpoint.get("/loki/api/v1/query_range", {
        "query": selector, "start": str(started_ns), "end": str(time.time_ns()),
        "direction": "forward", "limit": limit,
    })
    check(result.get("status") == "success" and result["data"]["resultType"] == "streams",
          "Loki did not return a stream result")
    streams = result["data"]["result"]
    check(sum(len(stream["values"]) for stream in streams) < limit, "Loki scan hit the sample limit")
    return streams


def log_rows(streams):
    for stream in streams:
        for ts, body, *structured in stream["values"]:
            fields = dict(stream["stream"])
            if structured:
                fields.update(structured[0])
            try:
                decoded = json.loads(body)
            except ValueError:
                decoded = {"event": body}
            if isinstance(decoded, dict):
                fields.update(decoded)
            yield {norm_key(k): v for k, v in fields.items()}, ts
