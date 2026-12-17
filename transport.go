// SPDX-License-Identifier: Apache-2.0

package pgcopyexporter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer/consumererror"
)

// copyTransport deliberately uses pgconn.CopyFrom, NOT pgx.CopyFrom (the
// row-oriented API). The latter adds PostgreSQL binary row framing, which is
// not part of GreptimeDB's OTLP COPY format.
type copyTransport interface {
	start(context.Context, component.Host) error
	shutdown(context.Context) error
	copy(context.Context, string, []byte) error
}

type pgxTransport struct {
	config *pgxpool.Config
	pool   *pgxpool.Pool
}

func parsePoolConfig(cfg *Config) (*pgxpool.Config, error) {
	poolConfig, err := pgxpool.ParseConfig(string(cfg.ConnectionString))
	if err != nil {
		// pgx ParseConfig errors include the original DSN. Do not expose secrets
		// through Collector config errors or logs, including wrapped errors.
		return nil, errors.New("invalid connection_string: expected a PostgreSQL URI or libpq connection string")
	}
	// pgxpool accepts non-positive durations but passes this one to time.NewTicker.
	if poolConfig.HealthCheckPeriod <= 0 {
		return nil, errors.New("pool_health_check_period must be positive")
	}
	poolConfig.MaxConns = cfg.MaxConnections
	// Connections are lazy, so temporary database outages at Collector startup
	// are handled by the normal export retry policy.
	poolConfig.MinConns = 0
	poolConfig.MinIdleConns = 0
	return poolConfig, nil
}

func (t *pgxTransport) start(ctx context.Context, _ component.Host) error {
	var err error
	t.pool, err = pgxpool.NewWithConfig(ctx, t.config)
	return err
}

func (t *pgxTransport) shutdown(context.Context) error {
	if t.pool != nil {
		t.pool.Close()
	}
	return nil
}

func (t *pgxTransport) copy(ctx context.Context, sql string, payload []byte) error {
	if t.pool == nil {
		return errors.New("PostgreSQL COPY exporter has not started")
	}
	conn, err := t.pool.Acquire(ctx)
	if err != nil {
		return classifyError(fmt.Errorf("acquire PostgreSQL connection: %w", err))
	}
	defer conn.Release()

	// One complete Export{Metrics,Trace,Logs}ServiceRequest per COPY. No row
	// encoding, binary COPY header, or delimited protobuf envelope is added.
	tag, err := conn.Conn().PgConn().CopyFrom(ctx, bytes.NewReader(payload), sql)
	if err != nil {
		return classifyError(fmt.Errorf("PostgreSQL COPY: %w", err))
	}
	if !strings.HasPrefix(tag.String(), "COPY ") {
		return consumererror.NewPermanent(errors.New("copy_sql did not return a COPY command tag"))
	}
	// Affected rows do not equal the input record count (e.g. filtered logs or
	// partially accepted metrics). Do not retry a successful COPY on a mismatch.
	return nil
}

// Transport failures and transient SQLSTATEs may be retried. Invalid SQL,
// permissions, schema/data errors and authentication failures are permanent.
func classifyError(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	if len(pgErr.Code) >= 2 {
		switch pgErr.Code[:2] {
		case "08", "40", "53", "58", "XX":
			return err
		}
	}
	switch pgErr.Code {
	// GreptimeDB maps rate limiting to 54000 and RegionNotReady, RegionBusy
	// and TableUnavailable to 55000. Other class 54/55 errors may be permanent.
	case "54000", "55000", "55P03", "57014", "57P01", "57P02", "57P03":
		return err
	default:
		return consumererror.NewPermanent(err)
	}
}
