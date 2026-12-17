# `pgcopy` exporter

**An [OpenTelemetry Collector](https://opentelemetry.io/docs/collector/) exporter that writes OTLP metrics, traces, and logs to [GreptimeDB](https://greptime.com/) over its PostgreSQL-compatible endpoint, using `COPY FROM STDIN WITH (FORMAT otlp)`.**

| | |
| --- | --- |
| Component type | `pgcopy` |
| Pipelines | `metrics`, `traces`, `logs` |
| Stability | alpha |
| Go module | `github.com/GreptimeTeam/otel-pgcopy-exporter` |
| Built against | OpenTelemetry Collector **v0.165.0** / **v1.71.0** |
| Compatible with | GreptimeDB **1.4** and above |
| License | Apache-2.0 |

`pgcopy` is a third-party component: it is not part of the upstream Collector or Contrib distributions. Build it into your own Collector with the [OpenTelemetry Collector Builder (OCB)](https://github.com/open-telemetry/opentelemetry-collector/tree/main/cmd/builder) — a ready-made manifest is included.

## Why use it

- **It reuses the PostgreSQL entry point.** GreptimeDB exposes a PostgreSQL wire-protocol endpoint (port `4003` by default — see [Protocols: PostgreSQL](https://docs.greptime.com/user-guide/protocols/postgresql/)). If that port, its credentials, and its TLS settings are already in place for `psql` or BI tooling, the exporter slots in without opening the OTLP ports. Connections use the standard [`pgx`](https://github.com/jackc/pgx) driver, so every pgx connection option (TLS modes, client certificates, connect timeout) applies.
- **No client-side row encoding.** Each batch is sent as a single standard [OTLP](https://opentelemetry.io/docs/specs/otlp/) protobuf request — the same bytes an OTLP/HTTP exporter would send. GreptimeDB decodes it server-side and runs its regular OTLP ingestion pipelines, so the data model, auto-created tables, and pipeline options are GreptimeDB's own.
- **Standard exporter behavior.** Each signal gets its own connection pool, sending queue, timeout, and retry loop, configured like any other Collector exporter.

## Requirements

- **GreptimeDB 1.4 or newer.** `FORMAT otlp` is a GreptimeDB extension of PostgreSQL's `COPY`; the exporter does **not** work with a stock PostgreSQL server or with earlier GreptimeDB releases. See the [GreptimeDB release notes](https://github.com/GreptimeTeam/greptimedb/releases).
- **A Collector build containing the exporter** (see below). Building one requires Go 1.26 or newer, or the Nix dev shell in this repository.

## Getting started

### 1. Build a Collector that includes the exporter

Every [release](https://github.com/GreptimeTeam/otel-pgcopy-exporter/releases) ships prebuilt `otelcol-pgcopy` binaries for Linux and macOS (`amd64` and `arm64`) with SHA256 checksums, built from the bundled manifest. To build it yourself from a checkout of this repository:

```sh
make collector        # → ./_build/otelcol-pgcopy
```

To add the exporter to your own distribution, add it to your OCB manifest
([`builder-config.yaml`](builder-config.yaml) is a complete example):

```yaml
exporters:
  - gomod: github.com/GreptimeTeam/otel-pgcopy-exporter v0.1.1
    name: pgcopyexporter
```

Use `v0.1.1` or a later published tag. The `v0.1.0` tag declares a different module path and cannot be imported directly. If no compatible tag is available, use `v0.0.0` and add `path: /absolute/path/to/otel-pgcopy-exporter` alongside `name` to build from this checkout. Keep `name` explicit because the repository name contains hyphens and is not a valid Go identifier.

```sh
go run go.opentelemetry.io/collector/cmd/builder@v0.165.0 --config=builder-config.yaml
```

### 2. Write a Collector configuration

```yaml
# otelcol.yaml
receivers:
  otlp:
    protocols:
      grpc:
        endpoint: 127.0.0.1:4317
      http:
        endpoint: 127.0.0.1:4318

processors:
  memory_limiter:
    check_interval: 1s
    limit_mib: 512
  batch:
    timeout: 1s
    send_batch_size: 1024

exporters:
  pgcopy:
    connection_string: ${env:GREPTIMEDB_PG_DSN}

service:
  pipelines:
    metrics:
      receivers: [otlp]
      processors: [memory_limiter, batch]
      exporters: [pgcopy]
    traces:
      receivers: [otlp]
      processors: [memory_limiter, batch]
      exporters: [pgcopy]
    logs:
      receivers: [otlp]
      processors: [memory_limiter, batch]
      exporters: [pgcopy]
```

### 3. Run it and check the data

```sh
# Local development only — use sslmode=verify-full in production (see TLS and credentials).
export GREPTIMEDB_PG_DSN='postgres://localhost:4003/public?sslmode=disable'
./_build/otelcol-pgcopy --config=otelcol.yaml
```

Point any OpenTelemetry SDK or upstream Collector at `127.0.0.1:4317` (gRPC) or `127.0.0.1:4318` (HTTP). Once the `batch` processor flushes (about a second), the records land in GreptimeDB's default OTLP tables:

```sh
psql "$GREPTIMEDB_PG_DSN" -c "SELECT count(*) FROM opentelemetry_logs"
psql "$GREPTIMEDB_PG_DSN" -c "SELECT count(*) FROM opentelemetry_traces"
```

Metrics are routed by GreptimeDB's OTLP metric pipeline to one table per metric, named after the metric.

The bundled [`examples/collector.yaml`](examples/collector.yaml) is the same pipeline with tuned queue, retry, and size settings. Both configurations listen on loopback only, without TLS or authentication — add both before exposing the receiver beyond localhost.

## Configuration

```yaml
exporters:
  pgcopy:
    connection_string: ${env:GREPTIMEDB_PG_DSN}
    timeout: 30s
    max_connections: 4
    max_payload_bytes: 67108864

    metrics:
      copy_sql: "COPY FROM STDIN WITH (FORMAT otlp, signal 'metrics')"
    traces:
      copy_sql: "COPY my_traces FROM STDIN WITH (FORMAT otlp, signal 'traces', pipeline_name 'greptime_trace_v2')"
    logs:
      copy_sql: "COPY observability.my_logs FROM STDIN WITH (FORMAT otlp, signal 'logs')"

    sending_queue:
      enabled: true
      num_consumers: 4
      sizer: bytes
      queue_size: 67108864
    retry_on_failure:
      enabled: true
      initial_interval: 5s
      max_interval: 30s
      max_elapsed_time: 5m
```

All pipelines share one `pgcopy` entry, but the Collector creates a separate exporter instance — with its own pool, queue, and retry loop — for each signal that uses it.

| Setting | Default | Description |
| --- | --- | --- |
| `connection_string` | *required* | PostgreSQL URI or libpq connection string accepted by pgx, e.g. `postgres://user:pass@host:4003/public?sslmode=verify-full`. Stored as an opaque value and masked in config dumps. |
| `timeout` | `30s` | Per-attempt timeout, covering connection acquisition and the whole `COPY` exchange. |
| `max_connections` | `4` | Maximum pool connections **per signal** (three signals use up to 12 connections). |
| `max_payload_bytes` | `67108864` | Maximum serialized OTLP request size in bytes. The default matches GreptimeDB's 64 MiB `COPY` limit. |
| `metrics.copy_sql` | `COPY FROM STDIN WITH (FORMAT otlp, signal 'metrics')` | `COPY` statement used for metrics. |
| `traces.copy_sql` | `COPY FROM STDIN WITH (FORMAT otlp, signal 'traces')` | `COPY` statement used for traces. |
| `logs.copy_sql` | `COPY FROM STDIN WITH (FORMAT otlp, signal 'logs')` | `COPY` statement used for logs. |
| `sending_queue` | enabled, 4 consumers, 1000 requests | Standard exporter-helper [queue settings](https://github.com/open-telemetry/opentelemetry-collector/blob/main/exporter/exporterhelper/README.md). `enabled: false` exports synchronously without a queue. |
| `retry_on_failure` | enabled, 5s → 30s, 5m max | Standard exponential backoff with jitter. A request is dropped once `max_elapsed_time` is exhausted. |

Connections are opened lazily, so an unreachable GreptimeDB never prevents Collector startup. Startup validates the configuration and the DSN syntax only — not credentials, permissions, or tables. All three `copy_sql` fields must be non-empty even for signals you do not use; the defaults satisfy this.

### Choosing where data lands with `copy_sql`

Each signal needs one complete `COPY ... FROM STDIN` statement with `FORMAT otlp` and the matching `signal`. The statement is sent to GreptimeDB verbatim, so all of GreptimeDB's `COPY` options — `pipeline_name`, `table_name`, `extract_keys`, and so on — are available (see [Pipeline configuration](https://docs.greptime.com/reference/pipeline/pipeline-config/)).

**Metrics** are routed by GreptimeDB's OTLP metric pipeline, which writes each metric to its own auto-created table. Metrics therefore accept neither a table name in the SQL nor `table_name`.

**Traces and logs** can target a table either in the SQL or with the `table_name` option:

```yaml
traces:
  # Table in the SQL; a qualified name also selects the database.
  copy_sql: "COPY observability.traces FROM STDIN WITH (FORMAT otlp, signal 'traces', pipeline_name 'greptime_trace_v2')"
logs:
  # Table via the WITH option; created in the connection's default database.
  copy_sql: "COPY FROM STDIN WITH (FORMAT otlp, signal 'logs', table_name 'app_logs', extract_keys 'service.name')"
```

When both are given, `table_name` sets the table while the SQL target still sets the database (`COPY observability.fallback FROM STDIN WITH (..., table_name 'app_logs')` writes to `observability.app_logs`). With neither, the server uses `opentelemetry_traces` and `opentelemetry_logs`. Tables are auto-created by the ingestion pipeline, subject to the database user's permissions. Column lists are not supported.

> [!IMPORTANT]
> `copy_sql` is not parsed or sanitized by the exporter; it only checks that the statement is non-empty and contains no NUL byte. Treat it like any other SQL an administrator runs: never derive it from telemetry attributes or other untrusted input, and connect with a least-privilege database user.

### TLS and credentials

`connection_string` accepts every [pgx/libpq connection parameter](https://www.postgresql.org/docs/current/libpq-connect.html#LIBPQ-PARAMKEYWORDS). For production, verify the server certificate and keep the secret out of YAML, shell history, and version control by referencing an environment variable:

```sh
export GREPTIMEDB_PG_DSN='postgres://ingest:password@db.example.com:4003/public?sslmode=verify-full&sslrootcert=/path/to/ca.pem&connect_timeout=10'
```

- Add `sslcert` and `sslkey` when the server requires client certificates.
- URI-encode special characters in usernames and passwords, or use a libpq-style `key=value` DSN.
- A malformed `connection_string` fails validation at startup with a generic message. The parser's own error is deliberately never logged because it contains the DSN. If set, `pool_health_check_period` must be positive.

## Delivery semantics and limits

**At-least-once delivery.** Requests are queued in memory and retried on transient errors. If GreptimeDB commits a batch but the acknowledgement is lost, the retry writes the batch again, so consumers should tolerate occasional duplicates. Queued data is lost when the Collector restarts; to persist the queue, add a `file_storage` extension to the build and set `sending_queue.storage`.

**What is retried.** Transport failures and timeouts are retryable. For PostgreSQL server errors, the exporter retries only these SQLSTATEs:

- All codes in classes `08` (connection exception), `40` (transaction rollback), `53` (insufficient resources), `58` (system error), and `XX` (internal error, including GreptimeDB storage unavailability).
- `54000` (GreptimeDB rate limiting), `55000` (region not ready, region busy, or table unavailable), and `55P03` (lock unavailable).
- `57014` (query canceled), `57P01` (admin shutdown), `57P02` (crash shutdown), and `57P03` (cannot connect now).

**What is dropped.** Everything else is permanent: invalid or unsupported `copy_sql`, malformed payloads, authentication failures (`28`), permission errors (`42501`), and so on. Permanent failures — and transient failures that outlast `max_elapsed_time` — cause the affected request to be dropped and an error to be logged. Dropping is deliberate: one bad statement should not block the pipeline forever.

**Backpressure.** With the default `block_on_overflow: false`, a full queue rejects new requests with a retryable error. Set `block_on_overflow: true` to make the pipeline wait for space instead. With `sizer: bytes`, keep `queue_size` at least as large as `max_payload_bytes` to admit a maximum-sized request into an empty queue. A request larger than the in-memory queue capacity is rejected even when blocking is enabled.

**Partial success is not reported.** GreptimeDB returns only a `COPY <rows>` tag, with no per-record detail like OTLP/HTTP's `partialSuccess`. The row count may legitimately differ from the number of input records (log pipelines can filter or expand records; metrics may be partially accepted), so every successful `COPY` is treated as full success and never retried on a count mismatch.

**Payload size.** Requests larger than `max_payload_bytes` are rejected locally — before any connection is opened — and dropped. This version does not split large requests. Keep batches under the limit with the `batch` processor, noting that `send_batch_max_size` bounds record *count*, not bytes, so a single very large log record can still exceed it. Do not raise `max_payload_bytes` above the server's limit. Use `memory_limiter` to bound process memory; a byte-sized queue bounds the queue only.

## How it works

For every non-empty export request the exporter:

1. Serializes the batch into one OTLP protobuf request (`ExportMetricsServiceRequest`, `ExportTraceServiceRequest`, or `ExportLogsServiceRequest`).
2. Acquires a connection from that signal's pgx pool.
3. Runs the signal's `copy_sql`, streaming the raw protobuf bytes as the `COPY` body.
4. Releases the connection when the server acknowledges.

No PostgreSQL row framing, binary `COPY` header, or length-prefixed envelope is added: GreptimeDB's `FORMAT otlp` decoder consumes the protobuf request directly. The driver may split one request across several `CopyData` messages, which is normal — each request is still exactly one `COPY` operation, and requests are never concatenated.

### PostgreSQL compatibility

The `COPY` protocol itself is standard PostgreSQL; the GreptimeDB-specific part is the `otlp` format decoder on the server. That is why the exporter works with an unmodified PostgreSQL driver, and why it cannot talk to a stock PostgreSQL server. Upstream PostgreSQL is discussing [making `COPY` formats extensible](https://www.postgresql.org/message-id/flat/20261110121106.55499-1-joaovictor.rito%40gmail.com) so that extensions can register new formats. If such an API lands, an OTLP decoder extension could bring the same capability to plain PostgreSQL — but that is a possibility, not a plan: nothing in that proposal implements OTLP, and GreptimeDB-specific options such as `pipeline_name` would not carry over.

## Development

The Nix flake provides Go and the lint/test toolchain on Linux and macOS (Nix flakes must be enabled):

```sh
nix develop            # or prefix each command with `nix develop -c`
make check             # gofmt, go vet, golangci-lint, unit + wire tests (race detector on)
make collector         # build ./_build/otelcol-pgcopy with OCB
make validate          # validate examples/collector.yaml without connecting
```

Without Nix, install Go 1.26+, `golangci-lint`, and `make` yourself. Dependencies, including OCB, are fetched with Go modules.

**Tests.** `make check` needs no external services. It covers configuration validation and secret-safe errors, protobuf payloads for all three signals, size limits, and raw `COPY` exchanges over a real pgx connection against an in-process wire backend (multi-message payloads, connection reuse, retries, permanent errors, cancellation).

**Live tests** need a GreptimeDB 1.4 or newer listening on port `4003` — for example, the release CI runs against:

```sh
docker run --rm --name greptimedb --publish 127.0.0.1:4003:4003 \
  greptime/greptimedb:v1.4.0-beta.1 standalone start --postgres-addr 0.0.0.0:4003

# Go integration test: writes unique tables, verifies them, then drops them.
GREPTIMEDB_PG_DSN='postgres://localhost:4003/public?sslmode=disable' \
  nix develop -c go test -tags=integration -run TestGreptimeDB -v ./...

# End-to-end: starts the built Collector with examples/collector.yaml, sends one
# metric, span, and log over OTLP/HTTP, and checks the stored rows with psql.
make collector
GREPTIMEDB_PG_DSN='postgres://localhost:4003/public?sslmode=disable' python3 tests/e2e.py
```

`tests/e2e.py` needs Python 3 and `psql`, and expects ports 4318 and 8888 (the Collector's own telemetry endpoint) to be free. It leaves its tables (`pgcopy_e2e_gauge`, `otel_traces`, `otel_logs`) in place for inspection and writes Collector logs and queried rows to `_build/e2e/`, so run it against a disposable database.

**CI** (`.github/workflows/ci.yaml`) runs `make check` and `make validate` on Linux and macOS. On Linux it also starts a pinned GreptimeDB `1.4.0-beta.1` container — the oldest release the exporter supports — builds the Collector, runs the e2e test against it, and uploads Collector and server logs as an artifact.

**Upgrading Collector versions.** Keep `go.mod`, the module versions in `builder-config.yaml`, and `OCB_VERSION` in the `Makefile` on the same Collector release. `_build/` holds generated distribution sources and binaries and is not committed.

**Releasing.** A release is a `vX.Y.Z` tag on `main` (`git tag -sa vX.Y.Z -m vX.Y.Z && git push origin vX.Y.Z`). It needs a `## vX.Y.Z` section in [`CHANGELOG.md`](CHANGELOG.md) — the [release workflow](.github/workflows/release.yaml) refuses to publish without one. Pushing the tag runs CI on the tagged commit and the release workflow, which builds `otelcol-pgcopy` for each platform (`make release VERSION=X.Y.Z`), publishes the binaries with checksums and auto-generated notes to the GitHub Release, and updates the exporter version quoted in this README. Collector version bumps are separate PRs, not part of a release.

## License

[Apache-2.0](LICENSE)
