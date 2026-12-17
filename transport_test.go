// SPDX-License-Identifier: Apache-2.0

package pgcopyexporter

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/config/configopaque"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/exporter/exporterhelper"
	"go.opentelemetry.io/collector/exporter/exportertest"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

type copyRecord struct {
	SQL     string
	Payload []byte
	Frames  int
}

// A minimal PostgreSQL wire backend, not a mocked pgx interface: these tests
// verify the real driver's handshake, raw CopyData bytes, framing and pooling.
func startCopyServer(t *testing.T, result func(copyRecord) string) (string, <-chan copyRecord) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	records := make(chan copyRecord, 100)
	var mu sync.Mutex
	connections := make(map[net.Conn]struct{})
	var workers sync.WaitGroup
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			connections[conn] = struct{}{}
			mu.Unlock()
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer func() { _ = conn.Close() }()
				defer func() { mu.Lock(); delete(connections, conn); mu.Unlock() }()
				backend := pgproto3.NewBackend(conn, conn)
				startup, err := backend.ReceiveStartupMessage()
				if err != nil {
					return
				}
				if _, ok := startup.(*pgproto3.StartupMessage); !ok {
					return
				}
				backend.Send(&pgproto3.AuthenticationOk{})
				backend.Send(&pgproto3.ParameterStatus{Name: "server_version", Value: "16.0"})
				backend.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
				backend.Send(&pgproto3.BackendKeyData{ProcessID: 1, SecretKey: []byte{0, 0, 0, 2}})
				backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
				if backend.Flush() != nil {
					return
				}
				var record copyRecord
				for {
					msg, err := backend.Receive()
					if err != nil {
						return
					}
					switch msg := msg.(type) {
					case *pgproto3.Query:
						record = copyRecord{SQL: msg.String}
						backend.Send(&pgproto3.CopyInResponse{OverallFormat: 1})
					case *pgproto3.CopyData:
						record.Payload = append(record.Payload, msg.Data...)
						record.Frames++
					case *pgproto3.CopyDone:
						records <- record
						code := ""
						if result != nil {
							code = result(record)
						}
						if code != "" {
							backend.Send(&pgproto3.ErrorResponse{Severity: "ERROR", Code: code, Message: "test rejection"})
						} else {
							backend.Send(&pgproto3.CommandComplete{CommandTag: []byte("COPY 1")})
						}
						backend.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
					case *pgproto3.Terminate:
						return
					default:
						return // no Parse/Bind or binary-row protocol expected
					}
					if backend.Flush() != nil {
						return
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-acceptDone
		mu.Lock()
		for conn := range connections {
			_ = conn.Close()
		}
		mu.Unlock()
		workers.Wait()
	})
	return "postgres://test@" + listener.Addr().String() + "/public?sslmode=disable", records
}

func awaitRecord(t *testing.T, records <-chan copyRecord) copyRecord {
	t.Helper()
	select {
	case record := <-records:
		return record
	case <-time.After(5 * time.Second):
		t.Fatal("no COPY received")
		return copyRecord{}
	}
}

func TestFactoryWireSignals(t *testing.T) {
	for _, signal := range []string{"metrics", "traces", "logs"} {
		t.Run(signal, func(t *testing.T) {
			dsn, records := startCopyServer(t, nil)
			cfg := validConfig()
			cfg.ConnectionString = configopaque.String(dsn)
			cfg.QueueConfig = configoptional.None[exporterhelper.QueueBatchConfig]()
			cfg.RetryConfig.Enabled = false
			factory := NewFactory()
			settings := exportertest.NewNopSettings(Type)
			ctx := context.Background()
			var exp component.Component
			switch signal {
			case "metrics":
				metrics, err := factory.CreateMetrics(ctx, settings, cfg)
				require.NoError(t, err)
				exp = metrics
				require.NoError(t, exp.Start(ctx, componenttest.NewNopHost()))
				require.NoError(t, metrics.ConsumeMetrics(ctx, sampleMetrics()))
				record := awaitRecord(t, records)
				require.Equal(t, cfg.Metrics.CopySQL, record.SQL)
				expected, err := (&pmetric.ProtoMarshaler{}).MarshalMetrics(sampleMetrics())
				require.NoError(t, err)
				require.Equal(t, expected, record.Payload)
			case "traces":
				traces, err := factory.CreateTraces(ctx, settings, cfg)
				require.NoError(t, err)
				exp = traces
				require.NoError(t, exp.Start(ctx, componenttest.NewNopHost()))
				require.NoError(t, traces.ConsumeTraces(ctx, sampleTraces()))
				record := awaitRecord(t, records)
				require.Equal(t, cfg.Traces.CopySQL, record.SQL)
				expected, err := (&ptrace.ProtoMarshaler{}).MarshalTraces(sampleTraces())
				require.NoError(t, err)
				require.Equal(t, expected, record.Payload)
			case "logs":
				cfg.Logs.CopySQL = "COPY destination.logs FROM STDIN WITH (FORMAT otlp, signal 'logs', table_name 'actual')"
				logs, err := factory.CreateLogs(ctx, settings, cfg)
				require.NoError(t, err)
				exp = logs
				require.NoError(t, exp.Start(ctx, componenttest.NewNopHost()))
				data := sampleLogs()
				data.ResourceLogs().At(0).ScopeLogs().At(0).LogRecords().At(0).Body().SetStr(strings.Repeat("large OTLP log", 16000))
				for range 2 {
					require.NoError(t, logs.ConsumeLogs(ctx, data))
					record := awaitRecord(t, records)
					require.Equal(t, cfg.Logs.CopySQL, record.SQL)
					expected, err := (&plog.ProtoMarshaler{}).MarshalLogs(data)
					require.NoError(t, err)
					require.Equal(t, expected, record.Payload)
					require.Greater(t, record.Frames, 1)
				}
			}
			require.NoError(t, exp.Shutdown(ctx))
		})
	}
}

func TestQueueAndRetries(t *testing.T) {
	for _, code := range []string{"40001", "55000", "42501"} {
		t.Run(code, func(t *testing.T) {
			var attempts atomic.Int32
			dsn, records := startCopyServer(t, func(copyRecord) string {
				if attempts.Add(1) == 1 {
					return code
				}
				return ""
			})
			cfg := validConfig()
			cfg.ConnectionString = configopaque.String(dsn)
			cfg.QueueConfig.Get().WaitForResult = true
			cfg.RetryConfig.InitialInterval = time.Millisecond
			cfg.RetryConfig.MaxInterval = 2 * time.Millisecond
			cfg.RetryConfig.MaxElapsedTime = time.Second
			exp, err := NewFactory().CreateLogs(context.Background(), exportertest.NewNopSettings(Type), cfg)
			require.NoError(t, err)
			require.NoError(t, exp.Start(context.Background(), componenttest.NewNopHost()))
			err = exp.ConsumeLogs(context.Background(), sampleLogs())
			if code == "40001" || code == "55000" {
				require.NoError(t, err)
				require.EqualValues(t, 2, attempts.Load())
				first, second := awaitRecord(t, records), awaitRecord(t, records)
				require.Equal(t, first.Payload, second.Payload)
			} else {
				require.Error(t, err)
				require.True(t, consumererror.IsPermanent(err))
				require.EqualValues(t, 1, attempts.Load())
			}
			require.NoError(t, exp.Shutdown(context.Background()))
		})
	}
}

func TestCopyDeadline(t *testing.T) {
	release := make(chan struct{})
	dsn, _ := startCopyServer(t, func(copyRecord) string { <-release; return "" })
	cfg := validConfig()
	cfg.ConnectionString = configopaque.String(dsn)
	poolConfig, err := parsePoolConfig(cfg)
	require.NoError(t, err)
	transport := &pgxTransport{config: poolConfig}
	require.NoError(t, transport.start(context.Background(), componenttest.NewNopHost()))
	defer func() { require.NoError(t, transport.shutdown(context.Background())) }()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = transport.copy(ctx, cfg.Logs.CopySQL, []byte("payload"))
	close(release) // allow the driver's asynchronous connection cleanup to finish
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, time.Since(start), 2*time.Second)
}

func TestClassifyErrors(t *testing.T) {
	for _, code := range []string{"08006", "40001", "53300", "54000", "58030", "XX000", "55000", "55P03", "57014", "57P01", "57P02", "57P03"} {
		err := classifyError(fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: code}))
		require.False(t, consumererror.IsPermanent(err), code)
	}
	for _, code := range []string{"22000", "22P04", "28P01", "42501", "42P01", "42601", "0A000", "54011", "55006", "57P04", ""} {
		err := classifyError(&pgconn.PgError{Code: code})
		require.True(t, consumererror.IsPermanent(err), code)
	}
	failure := errors.New("connection reset")
	require.ErrorIs(t, classifyError(failure), failure)
}
