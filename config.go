// SPDX-License-Identifier: Apache-2.0

package pgcopyexporter

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/config/configopaque"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/config/configretry"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/exporter/exporterhelper"
)

// SignalConfig configures the SQL executed for one OTLP signal.
// CopySQL is trusted administrator-supplied SQL, not a template. The server
// validates its syntax and options. Never derive it from telemetry attributes.
type SignalConfig struct {
	CopySQL string `mapstructure:"copy_sql"`
}

// Config configures the pgcopy exporter. Each enabled signal gets its own
// connection pool, sending queue, and retry loop.
type Config struct {
	exporterhelper.TimeoutConfig `mapstructure:",squash"`
	RetryConfig                  configretry.BackOffConfig                                `mapstructure:"retry_on_failure"`
	QueueConfig                  configoptional.Optional[exporterhelper.QueueBatchConfig] `mapstructure:"sending_queue"`

	// ConnectionString accepts a PostgreSQL URI or libpq connection string.
	// Use sslmode=verify-full and a trusted CA for production connections.
	ConnectionString configopaque.String `mapstructure:"connection_string"`
	MaxConnections   int32               `mapstructure:"max_connections"`
	MaxPayloadBytes  int                 `mapstructure:"max_payload_bytes"`
	Metrics          SignalConfig        `mapstructure:"metrics"`
	Traces           SignalConfig        `mapstructure:"traces"`
	Logs             SignalConfig        `mapstructure:"logs"`
}

var _ confmap.Validator = (*Config)(nil)

func createDefaultConfig() component.Config {
	queue := exporterhelper.NewDefaultQueueConfig()
	queue.NumConsumers = 4
	return &Config{
		TimeoutConfig:   exporterhelper.TimeoutConfig{Timeout: 30 * time.Second},
		RetryConfig:     configretry.NewDefaultBackOffConfig(),
		QueueConfig:     configoptional.Some(queue),
		MaxConnections:  4,
		MaxPayloadBytes: 64 * 1024 * 1024,
		Metrics:         SignalConfig{CopySQL: "COPY FROM STDIN WITH (FORMAT otlp, signal 'metrics')"},
		Traces:          SignalConfig{CopySQL: "COPY FROM STDIN WITH (FORMAT otlp, signal 'traces')"},
		Logs:            SignalConfig{CopySQL: "COPY FROM STDIN WITH (FORMAT otlp, signal 'logs')"},
	}
}

// Validate checks local configuration without opening a database connection.
func (cfg *Config) Validate() error {
	_, err := cfg.validateAndParsePoolConfig()
	return err
}

func (cfg *Config) validateAndParsePoolConfig() (*pgxpool.Config, error) {
	if strings.TrimSpace(string(cfg.ConnectionString)) == "" {
		return nil, errors.New("connection_string is required")
	}
	if cfg.MaxConnections <= 0 {
		return nil, errors.New("max_connections must be positive")
	}
	if cfg.MaxPayloadBytes <= 0 {
		return nil, errors.New("max_payload_bytes must be positive")
	}
	for _, signal := range []struct {
		name   string
		config SignalConfig
	}{
		{"metrics", cfg.Metrics}, {"traces", cfg.Traces}, {"logs", cfg.Logs},
	} {
		if strings.TrimSpace(signal.config.CopySQL) == "" || strings.ContainsRune(signal.config.CopySQL, '\x00') {
			return nil, fmt.Errorf("%s.copy_sql must be nonempty and contain no NUL bytes", signal.name)
		}
	}
	if err := cfg.TimeoutConfig.Validate(); err != nil {
		return nil, err
	}
	if err := cfg.RetryConfig.Validate(); err != nil {
		return nil, err
	}
	if cfg.QueueConfig.HasValue() {
		if err := cfg.QueueConfig.Get().Validate(); err != nil {
			return nil, err
		}
	}
	return parsePoolConfig(cfg)
}
