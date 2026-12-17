// SPDX-License-Identifier: Apache-2.0

package pgcopyexporter

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/config/configopaque"
	"go.opentelemetry.io/collector/confmap"
)

func validConfig() *Config {
	cfg := createDefaultConfig().(*Config)
	cfg.ConnectionString = "postgres://user:secret@localhost:4003/public?sslmode=disable"
	return cfg
}

func TestConfig(t *testing.T) {
	t.Run("defaults", func(t *testing.T) { require.NoError(t, validConfig().Validate()) })
	for name, mutate := range map[string]func(*Config){
		"missing DSN": func(c *Config) { c.ConnectionString = "" },
		"invalid DSN": func(c *Config) { c.ConnectionString = "://bad" },
		"connections": func(c *Config) { c.MaxConnections = 0 },
		"payload":     func(c *Config) { c.MaxPayloadBytes = 0 },
		"timeout":     func(c *Config) { c.Timeout = -1 },
		"metrics SQL": func(c *Config) { c.Metrics.CopySQL = " " },
		"traces SQL":  func(c *Config) { c.Traces.CopySQL = "" },
		"logs SQL":    func(c *Config) { c.Logs.CopySQL = "COPY\x00" },
		"queue":       func(c *Config) { c.QueueConfig.Get().QueueSize = 0 },
		"retry":       func(c *Config) { c.RetryConfig.InitialInterval = -1 },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := validConfig()
			mutate(cfg)
			require.Error(t, cfg.Validate())
		})
	}
}

func TestConfigUnmarshal(t *testing.T) {
	cfg := createDefaultConfig().(*Config)
	conf := confmap.NewFromStringMap(map[string]any{
		"connection_string": "postgres://user:secret@localhost:4003/public?sslmode=disable",
		"timeout":           "10s",
		"max_connections":   2,
		"max_payload_bytes": 1048576,
		"logs":              map[string]any{"copy_sql": "COPY my_logs FROM STDIN WITH (FORMAT otlp, signal 'logs')"},
		"sending_queue":     map[string]any{"enabled": false},
		"retry_on_failure":  map[string]any{"enabled": false},
	})
	require.NoError(t, conf.Unmarshal(cfg))
	require.NoError(t, cfg.Validate())
	require.Contains(t, cfg.Logs.CopySQL, "COPY my_logs")
	require.Contains(t, cfg.Metrics.CopySQL, "signal 'metrics'")
	require.False(t, cfg.QueueConfig.HasValue())
	require.False(t, cfg.RetryConfig.Enabled)

	// Queue defaults survive partial configuration overrides.
	cfg = validConfig()
	conf = confmap.NewFromStringMap(map[string]any{"sending_queue": map[string]any{"queue_size": 7}})
	require.NoError(t, conf.Unmarshal(cfg))
	require.EqualValues(t, 7, cfg.QueueConfig.Get().QueueSize)
	require.Equal(t, 4, cfg.QueueConfig.Get().NumConsumers)
	require.NoError(t, cfg.Validate())
}

func TestInvalidDSNDoesNotLeakCredentials(t *testing.T) {
	cfg := validConfig()
	cfg.ConnectionString = configopaque.String("postgres://user:do-not-leak@localhost:invalid/public")
	err := cfg.Validate()
	require.Error(t, err)
	for cause := err; cause != nil; {
		require.NotContains(t, cause.Error(), "do-not-leak")
		unwrapper, ok := cause.(interface{ Unwrap() error })
		if !ok {
			break
		}
		cause = unwrapper.Unwrap()
	}
	require.False(t, strings.Contains(err.Error(), "do-not-leak"))
}

func TestPoolHealthCheckPeriod(t *testing.T) {
	for _, period := range []string{"0s", "-1s"} {
		t.Run(period, func(t *testing.T) {
			cfg := validConfig()
			cfg.ConnectionString += configopaque.String("&pool_health_check_period=" + period)
			require.EqualError(t, cfg.Validate(), "pool_health_check_period must be positive")
		})
	}
	cfg := validConfig()
	cfg.ConnectionString += "&pool_health_check_period=5s"
	require.NoError(t, cfg.Validate())
}

func TestPoolConfig(t *testing.T) {
	cfg := validConfig()
	cfg.ConnectionString += "&pool_min_conns=2&pool_min_idle_conns=2"
	cfg.MaxConnections = 3
	pc, err := parsePoolConfig(cfg)
	require.NoError(t, err)
	require.EqualValues(t, 3, pc.MaxConns)
	require.Zero(t, pc.MinConns)
	require.Zero(t, pc.MinIdleConns)
}
