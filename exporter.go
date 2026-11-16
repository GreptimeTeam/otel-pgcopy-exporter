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

func (e *copyExporter) checkSize(size int) error {
	if size > e.cfg.MaxPayloadBytes {
		return consumererror.NewPermanent(fmt.Errorf("OTLP payload is %d bytes, exceeding max_payload_bytes (%d); reduce the Collector batch size", size, e.cfg.MaxPayloadBytes))
	}
	return nil
}

func (e *copyExporter) pushMetrics(ctx context.Context, data pmetric.Metrics) error {
	if data.DataPointCount() == 0 {
		return nil
	}
	marshaler := &pmetric.ProtoMarshaler{}
	if err := e.checkSize(marshaler.MetricsSize(data)); err != nil {
		return err
	}
	payload, err := marshaler.MarshalMetrics(data)
	if err != nil {
		return consumererror.NewPermanent(fmt.Errorf("marshal OTLP metrics: %w", err))
	}
	return e.transport.copy(ctx, e.cfg.Metrics.CopySQL, payload)
}

func (e *copyExporter) pushTraces(ctx context.Context, data ptrace.Traces) error {
	if data.SpanCount() == 0 {
		return nil
	}
	marshaler := &ptrace.ProtoMarshaler{}
	if err := e.checkSize(marshaler.TracesSize(data)); err != nil {
		return err
	}
	payload, err := marshaler.MarshalTraces(data)
	if err != nil {
		return consumererror.NewPermanent(fmt.Errorf("marshal OTLP traces: %w", err))
	}
	return e.transport.copy(ctx, e.cfg.Traces.CopySQL, payload)
}

func (e *copyExporter) pushLogs(ctx context.Context, data plog.Logs) error {
	if data.LogRecordCount() == 0 {
		return nil
	}
	marshaler := &plog.ProtoMarshaler{}
	if err := e.checkSize(marshaler.LogsSize(data)); err != nil {
		return err
	}
	payload, err := marshaler.MarshalLogs(data)
	if err != nil {
		return consumererror.NewPermanent(fmt.Errorf("marshal OTLP logs: %w", err))
	}
	return e.transport.copy(ctx, e.cfg.Logs.CopySQL, payload)
}
