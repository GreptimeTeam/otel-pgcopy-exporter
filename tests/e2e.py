#!/usr/bin/env python3
"""Exercise the built Collector against a fresh GreptimeDB using OTLP and psql.

Requires python3, psql, _build/otelcol-pgcopy, and GREPTIMEDB_PG_DSN.
Run from the repository root. Uses examples/collector.yaml and fixed test tables;
use a disposable database (the tables are intentionally retained for debugging).
"""

import json
import os
from pathlib import Path
import socket
import subprocess
import time
import urllib.request


DSN = os.environ["GREPTIMEDB_PG_DSN"]
ARTIFACTS = Path("_build/e2e")
ARTIFACTS.mkdir(parents=True, exist_ok=True)


def sql(query):
    # -X ignores local psql configuration; ON_ERROR_STOP makes SQL errors fatal.
    # Pass the URI explicitly: PGDATABASE does not expand URI connection options.
    return subprocess.run(
        ["psql", "--dbname", DSN, "-X", "-A", "-t", "-v", "ON_ERROR_STOP=1", "-c", query],
        env={**os.environ, "PGCONNECT_TIMEOUT": "5"},
        capture_output=True,
        text=True,
        timeout=10,
        check=True,
    ).stdout.strip()


def wait_for(description, check, collector=None):
    deadline = time.monotonic() + 90
    last_error = None
    while time.monotonic() < deadline:
        if collector is not None and collector.poll() is not None:
            raise RuntimeError(f"Collector exited with status {collector.returncode}")
        try:
            if check():
                return
        except (OSError, subprocess.SubprocessError) as error:
            last_error = getattr(error, "stderr", None) or str(error)
        time.sleep(1)
    raise RuntimeError(f"Timed out waiting for {description}: {last_error}")


def receiver_ready():
    with socket.create_connection(("127.0.0.1", 4318), timeout=2):
        return True


def send(signal, payload):
    request = urllib.request.Request(
        f"http://127.0.0.1:4318/v1/{signal}",
        data=json.dumps(payload).encode(),
        headers={"Content-Type": "application/json"},
    )
    # Do not retry submissions: retries could hide duplicate writes.
    with urllib.request.urlopen(request, timeout=40) as response:
        result = json.load(response)
        if response.status != 200 or result.get("partialSuccess"):
            raise RuntimeError(f"{signal} export was not fully accepted: {result}")


def main():
    wait_for("GreptimeDB PostgreSQL endpoint", lambda: sql("SELECT 1") == "1")
    print("GreptimeDB:", sql("SELECT version()"), flush=True)
    now = time.time_ns()
    resource = {"attributes": [{"key": "service.name", "value": {"stringValue": "pgcopy-e2e"}}]}
    scope = {"name": "pgcopy-e2e"}

    with (ARTIFACTS / "collector.log").open("w") as log:
        collector = subprocess.Popen(
            ["./_build/otelcol-pgcopy", "--config=examples/collector.yaml"],
            stdout=log,
            stderr=subprocess.STDOUT,
        )
        try:
            wait_for("OTLP HTTP receiver", receiver_ready, collector)
            send("metrics", {"resourceMetrics": [{
                "resource": resource,
                "scopeMetrics": [{"scope": scope, "metrics": [{
                    "name": "pgcopy_e2e_gauge",
                    "gauge": {"dataPoints": [{"timeUnixNano": str(now), "asDouble": 42.5}]},
                }]}],
            }]})
            send("traces", {"resourceSpans": [{
                "resource": resource,
                "scopeSpans": [{"scope": scope, "spans": [{
                    "traceId": "0123456789abcdef0123456789abcdef",
                    "spanId": "0123456789abcdef",
                    "name": "pgcopy-e2e-span",
                    "kind": 2,
                    "startTimeUnixNano": str(now),
                    "endTimeUnixNano": str(now + 1_000_000),
                    "status": {"code": 1},
                }]}],
            }]})
            send("logs", {"resourceLogs": [{
                "resource": resource,
                "scopeLogs": [{"scope": scope, "logRecords": [{
                    "timeUnixNano": str(now),
                    "observedTimeUnixNano": str(now),
                    "severityNumber": 9,
                    "severityText": "INFO",
                    "body": {"stringValue": "pgcopy-e2e-log"},
                }]}],
            }]})

            # The example enables batching and asynchronous exporter queues, so
            # HTTP acceptance is not proof of storage. Poll via PostgreSQL.
            for table, marker in (
                ("pgcopy_e2e_gauge", "42.5"),
                ("otel_traces", "pgcopy-e2e-span"),
                ("otel_logs", "pgcopy-e2e-log"),
            ):
                wait_for(
                    f"one row in {table}",
                    lambda: sql(f"SELECT count(*) FROM {table}") == "1",
                    collector,
                )
                # Dump the complete row to check payload content as well as
                # row counts without depending on evolving trace/log schemas.
                rows = sql(f"SELECT * FROM {table}")
                (ARTIFACTS / f"{table}.txt").write_text(rows + "\n")
                if marker not in rows:
                    raise AssertionError(f"{table}: missing {marker!r} in {rows!r}")
                print(f"Verified {table}: {rows}", flush=True)
        finally:
            collector.terminate()
            try:
                collector.wait(timeout=15)
            except subprocess.TimeoutExpired:
                collector.kill()
                collector.wait()


if __name__ == "__main__":
    main()
