// Package checkclickhouse provides ClickHouse database health checks over the
// native (binary) protocol.
package checkclickhouse

import (
	"context"
	"crypto/tls"
	"net"
	"strconv"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	checkconfig "github.com/fclairamb/solidping/server/internal/checkers/checkclickhouse/config"
	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation"
)

const microsecondsPerMilli = 1000.0

// ClickHouseChecker implements the Checker interface for ClickHouse database checks.
type ClickHouseChecker struct{}

// Type returns the check type identifier.
func (c *ClickHouseChecker) Type() checkerdef.CheckType {
	return checkerdef.CheckTypeClickHouse
}

// Validate checks if the configuration is valid. Every rule lives in the light
// `config` sub-package so an offline validator (`sp checks validate`) can run it
// without linking this checker's execution client.
func (c *ClickHouseChecker) Validate(spec *checkerdef.CheckSpec) error {
	return checkconfig.ValidateSpec(spec)
}

// buildOptions turns the config into native-protocol client options. The
// dialer receives the raw host:port, so a tunnel's bastion resolves the
// hostname.
func buildOptions(ctx context.Context, cfg *ClickHouseConfig) *clickhouse.Options {
	timeout := cfg.ResolvedTimeout()

	opts := &clickhouse.Options{
		Protocol: clickhouse.Native,
		Addr:     []string{net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.ResolvedPort()))},
		Auth: clickhouse.Auth{
			Database: cfg.ResolvedDatabase(),
			Username: cfg.ResolvedUsername(),
			Password: cfg.Password,
		},
		DialTimeout:  timeout,
		ReadTimeout:  timeout,
		MaxOpenConns: 1,
		MaxIdleConns: 1,
	}

	if cfg.Secure {
		opts.TLS = &tls.Config{
			ServerName:         cfg.Host,
			InsecureSkipVerify: !cfg.TLSVerify,
		}
	}

	// A custom DialContext replaces the driver's whole dial, TLS included, so
	// this reproduces it: the tunnel, the egress guard (spec 2026-09-25-19) or
	// a plain dial, then TLS.
	dialer := checkerdef.OutboundDialerOr(ctx, &net.Dialer{Timeout: timeout})
	tlsConfig := opts.TLS

	opts.DialContext = func(dialCtx context.Context, addr string) (net.Conn, error) {
		conn, err := dialer.DialContext(dialCtx, "tcp", addr)
		if err != nil || tlsConfig == nil {
			return conn, err
		}

		tlsConn := tls.Client(conn, tlsConfig)
		if err := tlsConn.HandshakeContext(dialCtx); err != nil {
			_ = conn.Close()

			return nil, err
		}

		return tlsConn, nil
	}

	return opts
}

// Execute performs the check in a child process (spec 2026-12-29-02): the
// driver trusts sizes the server announces, and parses its replies in
// goroutines of its own, which nothing recovers.
func (c *ClickHouseChecker) Execute(ctx context.Context, config checkerdef.Config) (*checkerdef.Result, error) {
	cfg, err := checkerdef.AssertConfig[*ClickHouseConfig](config)
	if err != nil {
		return nil, err
	}

	return isolation.Execute(ctx, c.Type(), cfg, cfg.ResolvedTimeout())
}

// execute performs the ClickHouse check in the child process and returns the result.
func (c *ClickHouseChecker) execute(
	ctx context.Context,
	config checkerdef.Config,
) (*checkerdef.Result, error) {
	cfg, err := checkerdef.AssertConfig[*ClickHouseConfig](config)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, cfg.ResolvedTimeout())
	defer cancel()

	start := time.Now()

	metrics := map[string]any{}
	output := map[string]any{
		checkerdef.OutputKeyHost: cfg.Host,
		checkerdef.OutputKeyPort: cfg.ResolvedPort(),
		fieldDatabase:            cfg.ResolvedDatabase(),
		"secure":                 cfg.Secure,
	}

	if checkerdef.Tunneled(ctx) {
		output["tunneled"] = true
	}

	conn, err := clickhouse.Open(buildOptions(ctx, cfg))
	if err != nil {
		output[checkerdef.OutputKeyError] = "failed to open connection: " + err.Error()

		return &checkerdef.Result{
			Status:   checkerdef.StatusError,
			Duration: time.Since(start),
			Output:   output,
		}, nil
	}

	defer func() { _ = conn.Close() }()

	pingStart := time.Now()

	if pingErr := conn.Ping(ctx); pingErr != nil {
		return failure(ctx, start, nil, output, "ping failed: "+pingErr.Error(), "connection timeout"), nil
	}

	metrics["connection_time_ms"] = durationMs(time.Since(pingStart))

	if version, versionErr := conn.ServerVersion(); versionErr == nil && version != nil {
		output["server_version"] = version.Version.String()
	}

	queryStart := time.Now()

	output["query"] = cfg.ResolvedQuery()

	queryResult, err := executeQuery(ctx, conn, cfg.ResolvedQuery())
	if err != nil {
		return failure(ctx, start, metrics, output, err.Error(), "query timeout"), nil
	}

	metrics["query_time_ms"] = durationMs(time.Since(queryStart))
	metrics["total_time_ms"] = durationMs(time.Since(start))

	output["result"] = queryResult

	return &checkerdef.Result{
		Status:   checkerdef.StatusUp,
		Duration: time.Since(start),
		Metrics:  metrics,
		Output:   output,
	}, nil
}
