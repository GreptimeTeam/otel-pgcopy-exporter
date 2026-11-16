# OTLP PostgreSQL COPY exporter

An **experimental OpenTelemetry Collector exporter** that sends metrics, traces,
and logs to GreptimeDB using its PostgreSQL `COPY FROM STDIN WITH (FORMAT otlp)`
interface. It uses the standard [`pgx/v5`](https://github.com/jackc/pgx) Go driver.

- Collector component type: **`pgcopy`**
- Go package: **`pgcopyexporter`**
- Go module: `github.com/GreptimeTeam/pgcopyexporter`
- License: Apache-2.0

This is an exporter component, not a Collector service extension or a dynamically
loaded plugin. Add `NewFactory()` to a custom Collector distribution, or use the
included OpenTelemetry Collector Builder (OCB) manifest. The module path is the
intended publication path; local builds use the working directory and do not
require a published GitHub repository or module release.

## Server requirements

The server must implement GreptimeDB's **OTLP COPY format**. This is not the
standard PostgreSQL binary row format and does **not** work against ordinary
PostgreSQL. SQL destination tables for logs/traces require the support introduced
by [GreptimeDB PR #10449](https://github.com/GreptimeTeam/greptimedb/pull/10449).
For a server that supports only table-less OTLP COPY, put the destination in the
`table_name` WITH option instead.

## Background: extensible COPY and a possible PostgreSQL future

This exporter separates the transport from the ingestion format: PostgreSQL's
standard COPY protocol carries an OTLP protobuf request, while the server decodes
it and maps telemetry to storage. GreptimeDB implements that combination today,
so the exporter can use an ordinary PostgreSQL driver without converting OTLP
into PostgreSQL's row-oriented text, CSV, or binary formats on the client.

Upstream PostgreSQL is exploring a related building block in the
[“Make COPY format extendable” discussion](https://www.postgresql.org/message-id/flat/20261110121106.55499-1-joaovictor.rito%40gmail.com).
Started in December 2023, the proposal aims to let server-side extensions provide
formats such as Arrow, Parquet, and JSON rather than adding every format to core.
As of the thread's latest reply on **November 14, 2026**:

- **The internal groundwork has landed.** The COPY TO/FROM callback refactoring
  was committed in February 2025 and is present in PostgreSQL 18. It does not, by
  itself, allow extensions to register new formats.
- **Custom-format registration is still proposed, not merged.** The latest design
  favors C-level registration by loaded extensions, extension-owned state, and
  option-validation callbacks, with minimal disruption to built-in formats.
- **Real formats have been demonstrated, but the API is unfinished.** Reviewers
  tested NDJSON round trips with additional I/O exports. Outstanding work includes
  those exports, option/error-handling contracts, documentation, tests, and a
  rebase. The thread announces no final acceptance or release target.

If this API lands, an **OTLP format extension for upstream PostgreSQL** could be a
future application: an unmodified PostgreSQL server with that extension installed
could potentially accept OTLP through COPY. This would not mean OTLP support in
bare PostgreSQL, and the proposal does not implement an OTLP decoder or telemetry
schema. Such an extension would still need to define protobuf decoding, mapping
metrics/spans/logs to rows, supported options, and error handling.

Reusing this exporter would also require a compatible payload contract: one raw
OTLP request per COPY operation, with the signal selected by the configured SQL.
GreptimeDB-specific SQL and pipeline options would not automatically carry over.
**This is a possible future direction, not current PostgreSQL compatibility or a
committed roadmap.** Today, this exporter requires the server support described
above.

## Quick start with Nix

The pinned `flake.lock` provides Go and development tools on Linux and macOS:

```sh
nix develop
make check       # formatting, go vet, golangci-lint, race-enabled unit/wire tests
make collector   # build ./_build/otelcol-pgcopy using OCB
make validate    # build and validate examples/collector.yaml without connecting

# Local development only. Use TLS verification in production.
export GREPTIMEDB_PG_DSN='postgres://localhost:4003/public?sslmode=disable'
./_build/otelcol-pgcopy --config=examples/collector.yaml
```

Without an interactive shell, use `nix develop -c make check`, for example. Nix
flakes must be enabled. Go dependencies and OCB are downloaded normally via Go
modules; this is a development flake, not an offline Nix package build.

The example Collector accepts OTLP/gRPC at `127.0.0.1:4317` and OTLP/HTTP at
`127.0.0.1:4318`. Point an SDK's standard OTLP exporter at those endpoints. It
writes metrics through the metrics ingestion pipeline and writes traces/logs to
`otel_traces`/`otel_logs` respectively. The receiver is deliberately loopback-only
and has no TLS/authentication; configure both before exposing it remotely.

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
      queue_size: 33554432
    retry_on_failure:
      enabled: true
      initial_interval: 5s
      max_interval: 30s
      max_elapsed_time: 5m
```

Each pipeline uses the same exporter ID, but the Collector creates a separate
exporter instance, pool, queue, and retry loop for each signal.

| Setting | Default | Meaning |
| --- | --- | --- |
| `connection_string` | required | PostgreSQL URI or libpq-style connection string accepted by pgx. |
| `timeout` | `30s` | Per-attempt timeout, including acquiring/connecting a pool connection and completing COPY. |
| `max_connections` | `4` | Maximum concurrent connections **per signal**; three active signals can use 12 connections by default. |
| `max_payload_bytes` | `67108864` | Maximum encoded OTLP request size. Matches the current GreptimeDB 64 MiB COPY bound. |
| `metrics.copy_sql` | `COPY FROM STDIN WITH (FORMAT otlp, signal 'metrics')` | SQL used for metrics; metrics do not have a single destination table. |
| `traces.copy_sql` | `COPY FROM STDIN WITH (FORMAT otlp, signal 'traces')` | SQL used for traces; server defaults to `opentelemetry_traces`. |
| `logs.copy_sql` | `COPY FROM STDIN WITH (FORMAT otlp, signal 'logs')` | SQL used for logs; server defaults to `opentelemetry_logs`. |
| `sending_queue` | enabled, 4 consumers, 1000 requests | Standard Collector exporter-helper queue/batch configuration. The example instead bounds each signal's queue to 32 MiB of serialized request size; actual memory usage includes pdata/queue overhead. |
| `retry_on_failure` | enabled, 5s initial, 30s maximum, 5m elapsed | Standard Collector exponential backoff with jitter. |

Connections are lazy: temporary server unavailability does not prevent Collector
startup. Export attempts establish connections and use the retry policy. Startup
validates the configuration/DSN, not remote credentials, privileges, or tables.

### COPY SQL is passed through verbatim

There is no SQL template expansion or interpolation from telemetry data. Configure
one complete `COPY ... FROM STDIN` statement with `FORMAT otlp` and the matching
`signal` for each signal. GreptimeDB validates the statement and format options.
The exporter only validates that SQL is nonempty and contains no NUL byte; it is
**not a SQL parser or a security sandbox**. SQL must come from trusted
administrators, never from telemetry attributes or untrusted input. Use a
least-privilege database account.

The following, for example, uses GreptimeDB's existing `table_name` override and
pipeline options unchanged:

```yaml
logs:
  copy_sql: >-
    COPY observability.fallback FROM STDIN WITH
    (FORMAT otlp, signal 'logs', table_name 'actual_logs', extract_keys 'service.name')
```

For logs/traces, the server chooses `WITH table_name` over the SQL target's table
name over the signal's default. A qualified SQL target still sets catalog/schema:
the example writes to `observability.actual_logs`. Targets can be auto-created
by the ingestion pipeline, subject to server permissions. Metrics must not name
a SQL target or supply `table_name`. OTLP COPY does not accept a column list.

### TLS and credentials

Use pgx's standard connection-string settings, for example:

```sh
export GREPTIMEDB_PG_DSN='postgres://ingest:password@db.example.com:4003/public?sslmode=verify-full&sslrootcert=/path/to/ca.pem&connect_timeout=10'
```

`sslcert` and `sslkey` can be supplied for client certificates if required by the
server. URI-encode special characters in credentials or use a properly escaped
libpq DSN. Do not commit credentials to YAML, shell history, or source control.
The configuration uses Collector's opaque string type; malformed-DSN validation
errors deliberately do not wrap pgx parse errors because those contain the DSN.
PostgreSQL authentication and TLS negotiation are handled by pgx.

## Wire format and delivery semantics

For every nonempty export request:

1. Marshal pdata into one OTLP protobuf `ExportMetricsServiceRequest`,
   `ExportTraceServiceRequest`, or `ExportLogsServiceRequest`.
2. Acquire an exclusive connection from that signal's pgx pool.
3. Call **`conn.PgConn().CopyFrom(ctx, reader, copySQL)`** with the raw bytes.
4. Complete the COPY exchange and release the connection for reuse.

Do **not** substitute pgx's row-oriented `CopyFrom` API, `pgx.CopyFromRows`, or
`database/sql` row helpers: those add PostgreSQL row framing. The OTLP COPY format
requires neither a PostgreSQL binary COPY header nor a length-delimited protobuf
wrapper. The driver can split a single request across many `CopyData` messages;
only `CopyDone` ends the request. Requests are not concatenated into a single COPY.

The exporter-helper provides queueing, retries, timeouts, and exporter telemetry.
Transient connection errors and relevant SQLSTATEs are retried, including
serialization failures, resource exhaustion, GreptimeDB rate limiting (`54000`),
internal/storage errors (`XX`/`58`), and server unavailability. Invalid SQL,
unsupported formats/options, malformed data, authentication failures, and
permission denials are permanent. Permanent failures and exhausted retries cause
the helper to drop the affected request and report the failure. A full queue
returns backpressure according to its configured overflow policy.

**Delivery is at least once while requests remain queued/retryable, not exactly
once.** If the server commits an ingestion but the acknowledgement is lost, a
retry can duplicate data. The default queue is in memory and is lost on restart;
a persistent queue requires a storage extension in the custom Collector build
and the standard `sending_queue.storage` configuration.

A successful `COPY n` is accepted even if `n` differs from the input record count:
logs pipelines can filter/expand records, and OTLP ingestion can partially accept
metrics/spans. The COPY response contains no detailed OTLP partial-success
message. The exporter cannot identify/retry only rejected records and deliberately
does not retry successful COPY operations merely because their counts differ.

### Payload size and batching

Oversized protobuf requests are rejected locally as **permanent failures**, before
opening a connection. This version does not split them automatically. Configure
upstream batch sizes or exporter-helper byte-sized queue batching to stay below
the server limit, and remember that a single large log record can exceed the
limit on its own. `batch.send_batch_max_size` limits record count, not byte size.
Do not raise `max_payload_bytes` above the server's limit. Use a Collector memory
limiter as in the example; a bounded queue alone is not a process memory bound.

## Development and testing

```sh
nix develop -c make check
nix develop -c make validate

# Optional live-server test: writes unique tables, verifies rows, drops its tables.
# Requires permissions for all three signals, reads, and table creation/deletion.
GREPTIMEDB_PG_DSN='postgres://localhost:4003/public?sslmode=disable' \
  nix develop -c go test -tags=integration -run TestGreptimeDB -v ./...
```

### GitHub CI end-to-end test

The Linux `integration` job pulls the pinned
`greptime/greptimedb:v1.4.0-nightly-20261116` image on each push/PR, builds the
custom Collector from `builder-config.yaml` (using
this checkout's exporter), and runs `tests/e2e.py`. The test sends one metric,
span, and log through the example Collector's OTLP/HTTP receiver. All three
pipelines use the configured PostgreSQL COPY commands. The example configuration
uses the `table_name` WITH option for logs/traces because this pinned nightly does
not yet support SQL destination tables in COPY statements. It then polls with
`psql`, asserting one row per destination and checking the stored payloads.
Collector/server logs, queried rows, and the resolved image metadata are uploaded
as the `integration-logs` artifact, including on failure.

To reproduce against a **fresh, disposable** GreptimeDB instance with PostgreSQL
listening on port 4003 (requires Go, make, Python 3, and `psql`):

```sh
make collector
GREPTIMEDB_PG_DSN='postgres://localhost:4003/public?sslmode=disable' \
  python3 tests/e2e.py
```

The script starts/stops the Collector itself; port 4318 must be free. It retains
`pgcopy_e2e_gauge`, `otel_traces`, and `otel_logs` for debugging, so use a fresh
database for each run. Local diagnostics are written to `_build/e2e/`.

The normal test suite requires no external services. It checks configuration and
secret-safe errors, protobuf payloads for all three signals, size limits, raw
PostgreSQL COPY exchanges using the real pgx driver against a test wire backend,
multi-message payloads, connection reuse, queued retry/permanent-error behavior,
and cancellation. The wire backend is not a substitute for the optional live
GreptimeDB test.

The component/OCB dependencies are pinned to Collector **v0.165.0 / stable module
v1.71.0**. Go 1.26 or newer is required; the Nix lock currently supplies Go 1.27.
Keep the builder manifest, Makefile OCB version, and Go module versions aligned
when upgrading. `_build/` contains generated distribution sources and binaries
and is intentionally ignored.
