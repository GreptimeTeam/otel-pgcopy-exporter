// SPDX-License-Identifier: Apache-2.0

package pgcopyexporter

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/pdata/plog/plogotlp"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"
)

type recordingTransport struct {
	sql     string
	payload []byte
	calls   int
	err     error
}

func (*recordingTransport) start(context.Context, component.Host) error { return nil }
func (*recordingTransport) shutdown(context.Context) error              { return nil }
func (r *recordingTransport) copy(_ context.Context, sql string, payload []byte) error {
	r.calls++
	r.sql = sql
	r.payload = append([]byte(nil), payload...)
	return r.err
}

func sampleMetrics() pmetric.Metrics {
	md := pmetric.NewMetrics()
	rm := md.ResourceMetrics().AppendEmpty()
	rm.Resource().Attributes().PutStr("service.name", "copy-test")
	m := rm.ScopeMetrics().AppendEmpty().Metrics().AppendEmpty()
	m.SetName("copy_exporter_gauge")
	dp := m.SetEmptyGauge().DataPoints().AppendEmpty()
	dp.SetTimestamp(pcommon.Timestamp(1700000000000000000))
	dp.SetIntValue(42)
	return md
}

func sampleTraces() ptrace.Traces {
	td := ptrace.NewTraces()
	rs := td.ResourceSpans().AppendEmpty()
	rs.Resource().Attributes().PutStr("service.name", "copy-test")
	span := rs.ScopeSpans().AppendEmpty().Spans().AppendEmpty()
	span.SetName("copy-operation")
	span.SetTraceID(pcommon.TraceID{1, 2, 3})
	span.SetSpanID(pcommon.SpanID{4, 5, 6})
	span.SetStartTimestamp(pcommon.Timestamp(1700000000000000000))
	span.SetEndTimestamp(pcommon.Timestamp(1700000001000000000))
	return td
}

func sampleLogs() plog.Logs {
	ld := plog.NewLogs()
	rl := ld.ResourceLogs().AppendEmpty()
	rl.Resource().Attributes().PutStr("service.name", "copy-test")
	log := rl.ScopeLogs().AppendEmpty().LogRecords().AppendEmpty()
	log.SetTimestamp(pcommon.Timestamp(1700000000000000000))
	log.Body().SetStr("copied via pgx")
	return ld
}

func TestSignalPayloads(t *testing.T) {
	ctx := context.Background()
	cfg := validConfig()
	cfg.Metrics.CopySQL = "COPY FROM STDIN WITH (FORMAT otlp, signal 'metrics', promote_scope_attrs true)"
	cfg.Traces.CopySQL = "COPY other.traces FROM STDIN WITH (FORMAT otlp, signal 'traces', table_name 'overridden')"
	cfg.Logs.CopySQL = "COPY logs FROM STDIN WITH (FORMAT otlp, signal 'logs', extract_keys 'service.name')"
	r := &recordingTransport{}
	e := &copyExporter{cfg: cfg, transport: r}

	md := sampleMetrics()
	before, err := (&pmetric.ProtoMarshaler{}).MarshalMetrics(md)
	require.NoError(t, err)
	require.NoError(t, e.pushMetrics(ctx, md))
	require.Equal(t, cfg.Metrics.CopySQL, r.sql)
	mr := pmetricotlp.NewExportRequest()
	require.NoError(t, mr.UnmarshalProto(r.payload))
	require.Equal(t, int64(42), mr.Metrics().ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics().At(0).Gauge().DataPoints().At(0).IntValue())
	after, err := (&pmetric.ProtoMarshaler{}).MarshalMetrics(md)
	require.NoError(t, err)
	require.Equal(t, before, after)

	require.NoError(t, e.pushTraces(ctx, sampleTraces()))
	require.Equal(t, cfg.Traces.CopySQL, r.sql)
	tr := ptraceotlp.NewExportRequest()
	require.NoError(t, tr.UnmarshalProto(r.payload))
	require.Equal(t, "copy-operation", tr.Traces().ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0).Name())

	require.NoError(t, e.pushLogs(ctx, sampleLogs()))
	require.Equal(t, cfg.Logs.CopySQL, r.sql)
	lr := plogotlp.NewExportRequest()
	require.NoError(t, lr.UnmarshalProto(r.payload))
	require.Equal(t, "copied via pgx", lr.Logs().ResourceLogs().At(0).ScopeLogs().At(0).LogRecords().At(0).Body().Str())
	require.Equal(t, 3, r.calls)
}

func TestSendRejectsBeforeCopy(t *testing.T) {
	cfg := validConfig()
	r := &recordingTransport{}
	e := &copyExporter{cfg: cfg, transport: r}
	failure := errors.New("invalid protobuf")
	calls := 0
	marshal := func() ([]byte, error) {
		calls++
		return nil, failure
	}

	err := e.send(t.Context(), "logs", cfg.Logs, cfg.MaxPayloadBytes+1, marshal)
	require.True(t, consumererror.IsPermanent(err))
	require.Zero(t, calls)

	err = e.send(t.Context(), "logs", cfg.Logs, cfg.MaxPayloadBytes, marshal)
	require.True(t, consumererror.IsPermanent(err))
	require.ErrorIs(t, err, failure)
	require.Equal(t, 1, calls)
	require.Zero(t, r.calls)
}

func TestEmptyAndOversizedSignals(t *testing.T) {
	r := &recordingTransport{}
	cfg := validConfig()
	e := &copyExporter{cfg: cfg, transport: r}
	ctx := context.Background()
	require.NoError(t, e.pushMetrics(ctx, pmetric.NewMetrics()))
	require.NoError(t, e.pushTraces(ctx, ptrace.NewTraces()))
	require.NoError(t, e.pushLogs(ctx, plog.NewLogs()))
	require.Zero(t, r.calls)
	cfg.MaxPayloadBytes = 1
	for _, err := range []error{e.pushMetrics(ctx, sampleMetrics()), e.pushTraces(ctx, sampleTraces()), e.pushLogs(ctx, sampleLogs())} {
		require.Error(t, err)
		require.True(t, consumererror.IsPermanent(err))
	}
	require.Zero(t, r.calls)

	cfg.MaxPayloadBytes = (&plog.ProtoMarshaler{}).LogsSize(sampleLogs())
	require.NoError(t, e.pushLogs(ctx, sampleLogs())) // exact limit is accepted
	failure := errors.New("network unavailable")
	r.err = failure
	require.ErrorIs(t, e.pushLogs(ctx, sampleLogs()), failure)
}
