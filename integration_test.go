//go:build integration

// SPDX-License-Identifier: Apache-2.0

package pgcopyexporter

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/config/configopaque"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/exporter/exporterhelper"
	"go.opentelemetry.io/collector/exporter/exportertest"
	"go.opentelemetry.io/collector/pdata/pcommon"
)

// TestGreptimeDB runs against a GreptimeDB with FORMAT otlp support (1.4 and
// above, including the 1.4.0-beta.1 release CI pins). It writes metrics, traces, and
// logs to three unique tables, naming the traces and logs tables in the COPY statement
// itself, and checks rows via SQL before cleanup.
func TestGreptimeDB(t *testing.T) {
	dsn := os.Getenv("GREPTIMEDB_PG_DSN")
	if dsn == "" {
		t.Skip("set GREPTIMEDB_PG_DSN to run against GreptimeDB")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pc, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	// Unnamed prepared statements over the extended protocol: no statement cache, and
	// unlike pgx's simple protocol it does not require the server to advertise
	// standard_conforming_strings=on, which GreptimeDB 1.4.0-beta.1 does not send.
	pc.DefaultQueryExecMode = pgx.QueryExecModeExec
	conn, err := pgx.ConnectConfig(ctx, pc)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close(context.Background())) })

	suffix := time.Now().UnixNano()
	metricsTable := fmt.Sprintf("pgcopy_metrics_%d", suffix)
	tracesTable := fmt.Sprintf("pgcopy_traces_%d", suffix)
	logsTable := fmt.Sprintf("pgcopy_logs_%d", suffix)
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, table := range []string{metricsTable, tracesTable + "_services", tracesTable + "_operations", tracesTable, logsTable} {
			_, err := conn.Exec(cleanupCtx, "DROP TABLE IF EXISTS "+pgx.Identifier{table}.Sanitize())
			if err != nil {
				t.Errorf("cleanup %s: %v", table, err)
			}
		}
	})

	cfg := validConfig()
	cfg.ConnectionString = configopaque.String(dsn)
	cfg.QueueConfig = configoptional.None[exporterhelper.QueueBatchConfig]()
	cfg.RetryConfig.Enabled = false
	cfg.Traces.CopySQL = fmt.Sprintf("COPY %s FROM STDIN WITH (FORMAT otlp, signal 'traces', pipeline_name 'greptime_trace_v2')", pgx.Identifier{tracesTable}.Sanitize())
	cfg.Logs.CopySQL = fmt.Sprintf("COPY %s FROM STDIN WITH (FORMAT otlp, signal 'logs')", pgx.Identifier{logsTable}.Sanitize())
	factory := NewFactory()
	settings := exportertest.NewNopSettings(Type)
	host := componenttest.NewNopHost()

	md := sampleMetrics()
	metric := md.ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics().At(0)
	metric.SetName(metricsTable)
	metric.Gauge().DataPoints().At(0).SetTimestamp(pcommon.NewTimestampFromTime(time.Now()))
	metrics, err := factory.CreateMetrics(ctx, settings, cfg)
	require.NoError(t, err)
	require.NoError(t, metrics.Start(ctx, host))
	defer func() { require.NoError(t, metrics.Shutdown(context.Background())) }()
	require.NoError(t, metrics.ConsumeMetrics(ctx, md))

	traces, err := factory.CreateTraces(ctx, settings, cfg)
	require.NoError(t, err)
	require.NoError(t, traces.Start(ctx, host))
	defer func() { require.NoError(t, traces.Shutdown(context.Background())) }()
	require.NoError(t, traces.ConsumeTraces(ctx, sampleTraces()))

	logs, err := factory.CreateLogs(ctx, settings, cfg)
	require.NoError(t, err)
	require.NoError(t, logs.Start(ctx, host))
	defer func() { require.NoError(t, logs.Shutdown(context.Background())) }()
	require.NoError(t, logs.ConsumeLogs(ctx, sampleLogs()))

	for _, table := range []string{metricsTable, tracesTable, logsTable} {
		var count int64
		require.NoError(t, conn.QueryRow(ctx, "SELECT count(*) FROM "+pgx.Identifier{table}.Sanitize()).Scan(&count))
		require.EqualValues(t, 1, count, table)
	}
}
