# Changelog

All notable changes to this project are documented in this file. The format follows
the OpenTelemetry Collector's own changelogs: one section per release, with the
pull requests that made each change.

## Unreleased

### 🐞 Bug fixes 🐞

- Align the Go module path with `github.com/GreptimeTeam/otel-pgcopy-exporter` and set
  `name: pgcopyexporter` in the Collector Builder manifest.
- Retry GreptimeDB SQLSTATE `55000` when a region is busy or not ready, or a table is unavailable.
- Reject non-positive `pool_health_check_period` values before they can crash the Collector.
- Increase the example byte queue to 64 MiB per signal to match the payload limit and document
  the exact SQLSTATE retry policy.

## v0.1.0

First alpha release of the `pgcopy` exporter, built against OpenTelemetry Collector
v0.165.0 / v1.71.0 and tested with GreptimeDB 1.4.0-beta.1.

### 💡 Enhancements 💡

- Initial `pgcopy` exporter: writes OTLP metrics, traces, and logs to GreptimeDB over its
  PostgreSQL-compatible endpoint using `COPY ... FROM STDIN WITH (FORMAT otlp)`, with a
  connection pool, sending queue, and retry loop per signal.
- CI ingests all three signals through `COPY` into a pinned GreptimeDB release and verifies
  the stored rows with `psql`. (#1, #2)
- Component stability is declared as alpha; tagged releases publish `otelcol-pgcopy`
  binaries for Linux and macOS. (#3)
