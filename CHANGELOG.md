# Changelog

All notable changes to this project are documented in this file. The format follows
the OpenTelemetry Collector's own changelogs: one section per release, with the
pull requests that made each change.

## Unreleased

## v0.1.1

Bug-fix release. This is the first tag that declares the repository's module path,
`github.com/GreptimeTeam/otel-pgcopy-exporter`, and can therefore be imported by the
Collector Builder; the `v0.1.0` tag declares a different path and cannot be imported.

### 🐞 Bug fixes 🐞

- Align the Go module path with `github.com/GreptimeTeam/otel-pgcopy-exporter` and set
  `name: pgcopyexporter` in the Collector Builder manifest. (#4)
- Retry GreptimeDB SQLSTATE `55000` when a region is busy or not ready, or a table is unavailable. (#4)
- Reject non-positive `pool_health_check_period` values before they can crash the Collector. (#4)
- Increase the example byte queue to 64 MiB per signal to match the payload limit and document
  the exact SQLSTATE retry policy. (#4)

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
