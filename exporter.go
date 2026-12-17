// SPDX-License-Identifier: Apache-2.0

// Package pgcopyexporter exports OTLP protobuf requests through GreptimeDB's
// PostgreSQL COPY FROM STDIN interface using the standard pgx Go driver.
package pgcopyexporter

import (
	"context"
	"fmt"

	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

type copyExporter struct {
	cfg       *Config
	transport copyTransport
}

// Defer marshaling until the size check passes to avoid allocating oversized payloads.
func (e *copyExporter) send(ctx context.Context, signal string, cfg SignalConfig, size int, marshal func() ([]byte, error)) error {
	if size > e.cfg.MaxPayloadBytes {
		return consumererror.NewPermanent(fmt.Errorf("OTLP payload is %d bytes, exceeding max_payload_bytes (%d); reduce the Collector batch size", size, e.cfg.MaxPayloadBytes))
	}
	payload, err := marshal()
	if err != nil {
		return consumererror.NewPermanent(fmt.Errorf("marshal OTLP %s: %w", signal, err))
	}
	return e.transport.copy(ctx, cfg.CopySQL, payload)
}

func (e *copyExporter) pushMetrics(ctx context.Context, data pmetric.Metrics) error {
	if data.DataPointCount() == 0 {
		return nil
	}
	marshaler := &pmetric.ProtoMarshaler{}
	return e.send(ctx, "metrics", e.cfg.Metrics, marshaler.MetricsSize(data), func() ([]byte, error) {
		return marshaler.MarshalMetrics(data)
	})
}

func (e *copyExporter) pushTraces(ctx context.Context, data ptrace.Traces) error {
	if data.SpanCount() == 0 {
		return nil
	}
	marshaler := &ptrace.ProtoMarshaler{}
	return e.send(ctx, "traces", e.cfg.Traces, marshaler.TracesSize(data), func() ([]byte, error) {
		return marshaler.MarshalTraces(data)
	})
}

func (e *copyExporter) pushLogs(ctx context.Context, data plog.Logs) error {
	if data.LogRecordCount() == 0 {
		return nil
	}
	marshaler := &plog.ProtoMarshaler{}
	return e.send(ctx, "logs", e.cfg.Logs, marshaler.LogsSize(data), func() ([]byte, error) {
		return marshaler.MarshalLogs(data)
	})
}
