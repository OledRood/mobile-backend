"""Track 2 experiment. Each trial uses a separate attachment and real deliveries."""
from collections import defaultdict
from datetime import datetime, timedelta
import hashlib
import json
from statistics import median
import time
import uuid

from checks import Failure, Pending, check, wait
from pipeline import SAMPLE, VARIANTS, metadata, verify_ready

ORIGINAL = hashlib.sha256(SAMPLE).hexdigest()


def utc(value):
    return datetime.fromisoformat(value.replace("Z", "+00:00"))


def jobs(row):
    return {j["version"]: j for j in row["jobs"]}


def deliveries(row, version):
    return [e for e in row["outbox"] if e["version"] == version]


def fingerprint(row):
    # Dynamic clock and transport bookkeeping are intentionally outside the
    # effect. Attempts, pointers, generations and timestamps remain comparable.
    return {k: row[k] for k in ("version", "status", "original", "updated_at", "jobs")}


class Versioned:
    def __init__(self, pipeline, ops):
        self.pipeline = pipeline
        self.c = pipeline.c
        self.e = self.c.evidence
        self.ops = ops
        self.timeout = pipeline.a.pipeline_timeout

    def state(self, att):
        attachment = str(uuid.UUID(att["id"]))
        value = self.ops.sql(f"""
SELECT json_build_object(
 'version', a.pipeline_version, 'status', a.status, 'original', a.object_key,
 'sha256', a.sha256, 'size', a.size_bytes, 'updated_at', a.updated_at, 'db_now', clock_timestamp(),
 'jobs', COALESCE((SELECT json_agg(json_build_object(
   'id', j.id, 'version', j.pipeline_version, 'generation', j.lease_generation,
   'attempt_count', j.attempts_started, 'lease_until', j.lease_until,
   'published_original', j.published_original_key,
   'variants', COALESCE((SELECT json_object_agg(v.name, json_build_object(
     'key',v.object_key,'sha256',v.sha256,'size',v.size_bytes,'width',v.width,'height',v.height))
     FROM attachment_variants v WHERE v.attachment_id=a.id AND v.pipeline_version=j.pipeline_version), '{{}}'),
   'attempts', COALESCE((SELECT json_agg(json_build_object(
     'attempt', x.attempt, 'generation', x.lease_generation,'started_at', x.started_at,
     'finished_at', x.finished_at, 'outcome', x.outcome, 'error_code', x.error_code) ORDER BY x.attempt)
     FROM attachment_attempts x WHERE x.job_id=j.id), '[]')
   ) ORDER BY j.pipeline_version) FROM attachment_jobs j WHERE j.attachment_id=a.id), '[]'),
 'outbox', COALESCE((SELECT json_agg(json_build_object(
   'id', o.id, 'job_id', j.id, 'version', j.pipeline_version, 'available_at', o.available_at,
   'sent_at', o.sent_at, 'envelope', o.payload) ORDER BY o.created_at,o.id)
   FROM outbox o JOIN attachment_jobs j ON o.job_id=j.id WHERE j.attachment_id=a.id), '[]')
) FROM attachments a WHERE a.id='{attachment}';
""")
        check(bool(value), "accepted attachment disappeared")
        state = json.loads(value)
        check(state["sha256"] == ORIGINAL and state["size"] == len(SAMPLE), "original metadata changed")
        return state

    def observe(self, name, att, row=None):
        row = self.state(att) if row is None else row
        self.e.event("versioned_state", stage=name, attachment=att["id"], state=row)
        return row

    def ready(self, att, version, job_id, started=None):
        started = time.monotonic() if started is None else started
        deadline = started + self.timeout
        while time.monotonic() < deadline:
            row = self.state(att)
            check(row["version"] == version and jobs(row).get(version, {}).get("id") == job_id,
                  "active version or job changed while waiting for ready")
            check(row["status"] in ("queued", "processing", "ready"), f"version {version} reached {row['status']}")
            if row["status"] == "ready" and time.monotonic() <= deadline:
                elapsed = time.monotonic() - started
                self.e.event("versioned_ready", version=version, job=job_id, seconds=elapsed)
                return elapsed
            time.sleep(0.25)
        raise Failure(f"version {version} did not reach ready within {self.timeout}s")

    def verify_s3(self, expected):
        # Read every named object, including historical published objects that
        # are no longer exposed by GET. Store digests and sizes, not the bodies.
        shell = self.ops.S3_SETUP + """for key do
  "$rc" object show "app/$S3_BUCKET/$key" >/tmp/attachment-test-object
  digest=$(sha256sum /tmp/attachment-test-object)
  size=$(wc -c </tmp/attachment-test-object)
  printf '%s %s %s\\n' "$key" "${digest%% *}" "$size"
done
"""
        result = self.ops.compose("run", "--rm", "--no-deps", "-T", "--entrypoint", "/bin/sh", "s3-init",
                                  "-c", shell, "attachments-versioned", *expected,
                                  label="read exact published S3 keys", timeout=30)
        rows = {}
        for line in result.stdout.decode().splitlines():
            key, sha256, size = line.split()
            check(key not in rows, "S3 returned duplicate keys")
            rows[key] = (sha256, int(size))
        self.e.event("versioned_s3", objects=rows)
        check(rows == expected, "actual published S3 objects differ from recorded hashes or sizes")

    def verify(self, reader, att, version, expected_versions, stage):
        row = self.observe(stage, att)
        current = jobs(row)
        versions = {1, 2} if version == 2 else {1}
        check(set(current) == versions, "unexpected job versions")
        active = current[version]
        check(row["status"] == "ready" and row["version"] == version
              and row["original"] and row["original"] == active["published_original"], "wrong current published pointer")
        ready = verify_ready(self.c, reader, att, metadata(self.c, reader, att), decoder=self.pipeline.decoder)
        for item in ready["variants"]:
            db = active["variants"][item["name"]]
            check((db["sha256"], db["size"], db["width"], db["height"]) ==
                  (item["sha256"], item["size_bytes"], item["width"], item["height"]),
                  "HTTP variant differs from the current published DB row")
        expected = {}
        for v, job in current.items():
            if v not in expected_versions:
                check(not job["published_original"] and not job["variants"],
                      "superseded attempt published an unexpected result")
                continue
            check(set(job["variants"]) == set(VARIANTS), "published version has missing or duplicate variants")
            check(job["attempt_count"] == len(job["attempts"]) and job["attempts"]
                  and job["attempts"][-1]["outcome"] == "ready", "published job has no successful attempt")
            prefix = f"results/{att['id']}/v{v}/{job['generation']}/"
            keys = [job["published_original"], *[d["key"] for d in job["variants"].values()]]
            check(all(isinstance(k, str) and k.startswith(prefix) and not any(c.isspace() for c in k)
                      for k in keys) and len(set(keys)) == 4, "published keys do not isolate version and generation")
            expected[keys[0]] = (ORIGINAL, len(SAMPLE))
            expected.update({d["key"]: (d["sha256"], d["size"]) for d in job["variants"].values()})

        def cleaned():
            staging, actual = self.ops.list_key_sets(f"staging/{att['id']}/", f"results/{att['id']}/")
            self.e.event("versioned_listing", attachment=att["id"], staging=sorted(staging), results=sorted(actual))
            check(set(expected) <= actual, "cleanup lost a published object")
            return not staging and actual == set(expected)

        wait(cleaned, self.timeout, "unpublished objects or staging remained after cleanup")
        self.verify_s3(expected)
        if expected_versions == {1, 2}:
            check(all(current[1]["variants"][n]["sha256"] != current[2]["variants"][n]["sha256"] for n in VARIANTS),
                  "fixture does not distinguish the two pipeline outputs")
        return row

    def upgrade(self, att):
        attachment = att["id"]

        def cli():
            result = self.ops.compose("exec", "-T", self.ops.CLEANER, "/app/jobs", "upgrade",
                                      "-attachment-id", attachment, "-to-version", "2", label="operator upgrade")
            data = json.loads(result.stdout)
            check(data["attachment_id"] == attachment and data["pipeline_version"] == 2,
                  "upgrade returned the wrong attachment/version")
            data["job_id"] = str(uuid.UUID(data["job_id"]))
            return data

        first, repeated = cli(), cli()
        self.e.event("versioned_upgrade", first=first, repeated=repeated)
        check(first["queued"] is True and repeated["queued"] is False
              and first["job_id"] == repeated["job_id"], "upgrade retry created or selected a different job")
        row = self.state(att)
        check(set(jobs(row)) == {1, 2} and jobs(row)[2]["id"] == first["job_id"]
              and len(deliveries(row, 2)) == 1, "upgrade did not atomically create one v2 job and outbox")
        return first["job_id"]

    def started_v1(self):
        alice, bob, _, chat = self.c.bootstrap()
        return bob, self.c.attachment(alice, chat)[0]

    def ready_v1(self):
        reader, att = self.started_v1()
        self.ready(att, 1, jobs(self.state(att))[1]["id"])
        original = self.verify(reader, att, 1, {1}, "v1 baseline")
        self.ops.drained()
        return reader, att, original

    def no_dlq(self, previous):
        now = self.ops.queue("image.invalid")["messages_ready"]
        self.e.event("versioned_dlq", before=previous, after=now)
        check(now == previous, "valid stale or duplicate delivery went to DLQ")

    def duplicate_and_stale(self):
        reader, att, original = self.ready_v1()
        jid = self.upgrade(att)
        elapsed = self.ready(att, 2, jid)
        before = self.verify(reader, att, 2, {1, 2}, "before duplicate delivery")
        check(jobs(before)[1] == jobs(original)[1], "upgrade changed the previously published v1 job")
        self.ops.drained()
        dead = self.ops.queue("image.invalid")["messages_ready"]
        for version in (2, 1):
            outbox_id = self.ops.publish_fixture(att["id"], version=version)
            after = self.verify(reader, att, 2, {1, 2}, f"after valid v{version} delivery")
            injected = next(o for o in after["outbox"] if o["id"] == outbox_id)
            source = deliveries(before, version)[0]
            check(injected["sent_at"] and injected["envelope"] == source["envelope"],
                  "injected job was not the original valid envelope")
            check(fingerprint(after) == fingerprint(before), "valid repeated/stale delivery changed the effect")
            self.no_dlq(dead)
        check(all(j["attempt_count"] == 1 for j in jobs(after).values()), "duplicate started another attempt")
        return after, elapsed

    def reorder(self):
        self.ops.compose("stop", "-t", "4", self.ops.RELAY)
        oid = None
        try:
            reader, att = self.started_v1()
            queued = self.observe("v1 committed, relay stopped", att)
            (old,) = deliveries(queued, 1)
            check(old["sent_at"] is None and jobs(queued)[1]["attempt_count"] == 0, "v1 leaked before reorder")
            oid = str(uuid.UUID(old["id"]))
            changed = self.ops.sql(f"""UPDATE outbox SET available_at=clock_timestamp()+interval '12 hours'
WHERE id='{oid}' AND sent_at IS NULL RETURNING id""").splitlines()
            check(changed == [oid, "UPDATE 1"], "could not delay the original v1 outbox row")
            jid = self.upgrade(att)
            held = self.observe("v1 delayed while v2 queued", att)
            self.ops.start(self.ops.RELAY)
            elapsed = self.ready(att, 2, jid)
            before = self.verify(reader, att, 2, {2}, "v2 ready before release of v1")
            check(deliveries(before, 1)[0]["id"] == oid and deliveries(before, 1)[0]["sent_at"] is None
                  and jobs(before)[1]["attempt_count"] == 0, "old intent disappeared or was delivered ahead of v2")
            dead = self.ops.queue("image.invalid")["messages_ready"]
            self.release_outbox(oid)
            self.ops.await_publication(oid)
            after = self.verify(reader, att, 2, {2}, "after original v1 delivery")
            v1, v2 = deliveries(after, 1)[0], deliveries(after, 2)[0]
            check(v1["envelope"] == old["envelope"] == deliveries(held, 1)[0]["envelope"]
                  and v1["sent_at"] and v2["sent_at"] and utc(v1["sent_at"]) > utc(v2["sent_at"]),
                  "broker publication order or original envelope does not prove reorder")
            check(fingerprint(after) == fingerprint(before) and jobs(after)[2]["attempt_count"] == 1,
                  "v1 sent after v2 changed jobs or published data")
            self.no_dlq(dead)
            return after, elapsed
        finally:
            if oid:
                self.release_outbox(oid)
            self.ops.start(self.ops.RELAY)

    def release_outbox(self, oid):
        self.ops.sql(f"UPDATE outbox SET available_at=clock_timestamp() WHERE id='{oid}' AND sent_at IS NULL")

    def arm(self, point):
        self.ops.clean_point(point)
        (self.ops.marker_dir() / (point + ".arm")).touch(exist_ok=False)

    def marker(self, point, jid):
        path = self.ops.marker_dir() / (point + ".hit")
        value = self.ops.until(lambda: path.read_text().strip() if path.is_file() else None,
                               f"no marker for {point}", seconds=30)
        check(value == jid, f"{point} marker was from a different job")
        self.e.event("versioned_marker", point=point, job=jid)

    def release(self, point):
        (self.ops.marker_dir() / (point + ".release")).touch()

    def crash(self, point):
        reader, att, baseline = self.ready_v1()
        cid = self.ops.one_container(self.ops.WORKER)
        self.arm(point)
        try:
            jid = self.upgrade(att)
            self.marker(point, jid)
            row = self.observe("before crash", att)
            job = jobs(row)[2]
            check(row["status"] == "processing" and job["attempt_count"] == 1 and job["lease_until"],
                  "marker did not hold an active v2 attempt")
            expected = 0 if point == "before_objects" else 4
            prefix = f"results/{att['id']}/v2/{job['generation']}/"
            objects = self.ops.list_key_sets(prefix)[0]
            check(len(objects) == expected, "S3 side effect does not match the intended crash window")
            work_end = utc(job["attempts"][0]["started_at"]) + timedelta(
                seconds=self.ops.runtime()["job_timeout_seconds"])
            deadline = min(utc(job["lease_until"]), work_end)
            read_started = time.monotonic()
            remaining = (deadline - utc(self.state(att)["db_now"])).total_seconds()
            check(remaining > 0, "work deadline or lease elapsed before crash")
            started = time.monotonic()
            self.ops.run(["docker", "kill", "--signal", "KILL", cid], "kill held worker", timeout=8)
            check(time.monotonic() - read_started < remaining, "SIGKILL did not land while attempt was held")
            self.e.event("versioned_crash", point=point, container=cid, job=jid,
                         work_budget_remaining_s=remaining, object_keys=sorted(objects))
        finally:
            self.release(point)
            self.ops.start(self.ops.WORKER)
        elapsed = self.ready(att, 2, jid, started)
        self.ops.drained()
        after = self.verify(reader, att, 2, {1, 2}, "after recovery")
        check(jobs(after)[1] == jobs(baseline)[1], "v2 crash changed historical v1")
        job = jobs(after)[2]
        check(job["attempt_count"] == 2 and
              [x["outcome"] for x in job["attempts"]] == ["lease_expired", "ready"] and
              job["generation"] > jobs(row)[2]["generation"], "crash did not recover in a new fenced attempt")
        return after, elapsed

    def workers(self, count):
        self.ops.compose("up", "-d", "--no-deps", "--no-build", "--scale", f"{self.ops.WORKER}={count}",
                         self.ops.WORKER, label=f"set {count} worker processes")

    def started_at(self, cid):
        return self.ops.run(["docker", "inspect", "-f", "{{.State.StartedAt}}", cid],
                            "old worker StartedAt").stdout.decode().strip()

    def rejection(self, cid, jid, since):
        result = self.ops.run(["docker", "logs", "--timestamps", "--since", since, cid],
                              "old worker finalization log")
        for line in (result.stdout + result.stderr).decode().splitlines():
            if "job finalization rejected" in line and jid in line:
                return line.split()[0]
        return None

    def late_worker(self):
        old_cid = self.ops.one_container(self.ops.WORKER)
        original_process = self.started_at(old_cid)
        budget = self.ops.runtime()["job_timeout_seconds"]
        point = "after_objects"
        self.arm(point)
        scaled = False
        try:
            reader, att = self.started_v1()
            jid = jobs(self.state(att))[1]["id"]
            self.marker(point, jid)
            hold = self.observe("v1 stopped after its S3 writes", att)
            old = jobs(hold)[1]
            check(hold["status"] == "processing" and old["attempt_count"] == 1 and old["lease_until"],
                  "v1 was not held with an active lease")
            prefix = f"results/{att['id']}/v1/{old['generation']}/"
            keys = self.ops.list_key_sets(prefix)[0]
            self.e.event("versioned_old_effect", job=jid, keys=sorted(keys))
            check(len(keys) == 4, "old worker did not write its output set")
            scaled = True
            self.workers(2)
            self.ops.until(lambda: self.ops.queue()["consumers"] == 2, "two workers did not join")
            check(self.started_at(old_cid) == original_process, "old worker was replaced")
            next_id = self.upgrade(att)
            elapsed = self.ready(att, 2, next_id)
            before = self.observe("v2 ready while v1 remains held", att)
            deadline = min(utc(old["lease_until"]), utc(old["attempts"][0]["started_at"]) + timedelta(seconds=budget))
            dead = self.ops.queue("image.invalid")["messages_ready"]
            released = utc(self.ops.sql("SELECT clock_timestamp()"))
            check(released < deadline, "old work deadline/lease elapsed before release")
            self.release(point)
            reject = self.ops.until(lambda: self.rejection(old_cid, jid, old["attempts"][0]["started_at"]),
                                    "resumed old worker did not reject finalization")
            self.e.event("versioned_rejected_commit", job=jid, container=old_cid, released_at=released.isoformat(),
                         rejected_at=reject, deadline=deadline.isoformat())
            check(released <= utc(reject) < deadline and self.started_at(old_cid) == original_process,
                  "old worker did not reach the version check within its original lease")
            self.ops.drained()
            after = self.verify(reader, att, 2, {2}, "after old worker rejection")
            check(jobs(after)[1]["attempt_count"] == 1 and jobs(after)[2]["attempt_count"] == 1
                  and jobs(after)[2] == jobs(before)[2] and after["original"] == before["original"]
                  and after["updated_at"] == before["updated_at"], "old worker overrode the v2 effect")
            self.no_dlq(dead)
            return after, elapsed
        finally:
            self.release(point)
            if scaled:
                self.workers(1)


def series(pipeline, repetitions):
    # Imported after acceptance has set the explicit Compose scope.
    import pipeline_action as ops

    if not ops.PROJECT or ops.PROJECT == "mobile-backend":
        raise Failure("explicit isolated versioned project required")
    try:
        ops.marker_dir()
    except ops.Unsupported as exc:
        raise Pending(str(exc)) from None
    pipeline.stand.public_topology()
    supported = ops.sql("""SELECT EXISTS (SELECT 1 FROM information_schema.columns
WHERE table_schema=current_schema() AND table_name='attachment_jobs'
AND column_name='published_original_key')""") == "t"
    if not supported:
        raise Pending("versioned pipeline migration is not installed on this stand")

    experiment = Versioned(pipeline, ops)
    cases = (
        ("duplicate-v2-and-stale-v1", experiment.duplicate_and_stale),
        ("reorder-v2-before-v1", experiment.reorder),
        ("crash-before-S3", lambda: experiment.crash("before_objects")),
        ("crash-after-S3", lambda: experiment.crash("after_objects")),
        ("late-v1-worker-after-v2", experiment.late_worker),
    )
    samples = defaultdict(list)
    digests = set()
    for repetition in range(1, repetitions + 1):
        for name, case in cases:
            start = time.monotonic()
            pipeline.c.evidence.event("versioned_trial_start", scenario=name, repetition=repetition)
            try:
                pipeline.action("reset")
                ops.one_container(ops.WORKER)
                ops.drained()
                row, ready_s = case()
                digest = {n: v["sha256"] for n, v in jobs(row)[2]["variants"].items()}
                digests.add(tuple(sorted(digest.items())))
                sample = {"status": "PASS", "ready_s": ready_s, "v2_sha256": digest,
                          "attempts": {v: j["attempt_count"] for v, j in jobs(row).items()}}
            except (Failure, RuntimeError, OSError, ValueError) as exc:
                note = str(exc) if isinstance(exc, (Failure, RuntimeError)) else type(exc).__name__
                sample = {"status": "FAIL", "reason": note}
            sample["elapsed_s"] = time.monotonic() - start
            samples[name].append(sample)
            pipeline.c.evidence.event("versioned_trial", scenario=name, repetition=repetition, **sample)
            print(f"{sample['status']}: {name}, repeat {repetition}/{repetitions}"
                  + (f" — {sample['reason']}" if "reason" in sample else ""), flush=True)

    aggregates = {}
    for name, trials in samples.items():
        ready = [r["ready_s"] for r in trials if r["status"] == "PASS"]
        aggregates[name] = {
            "attempted": len(trials), "passed": len(ready), "failed": len(trials) - len(ready),
            "ready_seconds": [min(ready), median(ready), max(ready)] if ready else None,
        }
    stable = len(digests) == 1
    pipeline.c.evidence.event("versioned_summary", repeats=repetitions, results=aggregates,
                              identical_v2=stable, v2_sha256=dict(next(iter(digests))) if stable else None)
    check(all(result["passed"] == repetitions for result in aggregates.values()) and stable,
          "versioned experiment failed a trial or produced different v2 checksums")
