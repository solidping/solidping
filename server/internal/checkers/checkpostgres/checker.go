// Package checkpostgres provides PostgreSQL database health checks.
package checkpostgres

import (
	"context"
	"net"
	"time"

	"github.com/lib/pq" // PostgreSQL driver registration + connector API

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	checkconfig "github.com/fclairamb/solidping/server/internal/checkers/checkpostgres/config"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation"
	"github.com/fclairamb/solidping/server/internal/checkers/sqlcheck"
)

// pqTunnelDialer adapts a checkerdef.ContextDialer to lib/pq's Dialer +
// DialerContext interfaces, binding the execution context so every connection is
// dialed through the SSH tunnel. pq hands it the raw host:port from the DSN (no
// local resolution), so the bastion resolves the hostname.
type pqTunnelDialer struct {
	ctx    context.Context //nolint:containedctx // pq's Dialer/DialTimeout are context-less; exec ctx bound here
	dialer checkerdef.ContextDialer
}

func (d pqTunnelDialer) Dial(network, address string) (net.Conn, error) {
	return d.dialer.DialContext(d.ctx, network, address)
}

func (d pqTunnelDialer) DialTimeout(network, address string, timeout time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(d.ctx, timeout)
	defer cancel()

	return d.dialer.DialContext(ctx, network, address)
}

func (d pqTunnelDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return d.dialer.DialContext(ctx, network, address)
}

// PostgreSQLChecker implements the Checker interface for PostgreSQL database checks.
type PostgreSQLChecker struct{}

// Type returns the check type identifier.
func (c *PostgreSQLChecker) Type() checkerdef.CheckType {
	return checkerdef.CheckTypePostgreSQL
}

// Validate checks if the configuration is valid. Every rule lives in the light
// `config` sub-package so an offline validator (`sp checks validate`) can run it
// without linking this checker's execution client.
func (c *PostgreSQLChecker) Validate(spec *checkerdef.CheckSpec) error {
	return checkconfig.ValidateSpec(spec)
}

// execParams holds resolved execution parameters with defaults applied.
type execParams struct {
	timeout time.Duration
	query   string
	port    int
	pqCfg   pq.Config
}

func newExecParams(cfg *PostgreSQLConfig) execParams {
	params := execParams{
		timeout: cfg.Timeout,
		query:   cfg.Query,
		port:    cfg.Port,
	}

	if params.timeout == 0 {
		params.timeout = defaultTimeout
	}

	params.pqCfg = buildPQConfig(cfg, params.timeout)

	if params.query == "" {
		params.query = defaultQuery
	}

	if params.port == 0 {
		params.port = defaultPort
	}

	return params
}

// Execute performs the check in a child process (spec 2026-12-29-02): the
// driver allocates sizes the server announces, and an out of memory of the Go
// runtime ends the process.
func (c *PostgreSQLChecker) Execute(ctx context.Context, config checkerdef.Config) (*checkerdef.Result, error) {
	cfg, err := checkerdef.AssertConfig[*PostgreSQLConfig](config)
	if err != nil {
		return nil, err
	}

	return isolation.Execute(ctx, c.Type(), cfg, newExecParams(cfg).timeout)
}

// execute performs the PostgreSQL check in the child process and returns the result.
func (c *PostgreSQLChecker) execute(
	ctx context.Context,
	config checkerdef.Config,
) (*checkerdef.Result, error) {
	cfg, err := checkerdef.AssertConfig[*PostgreSQLConfig](config)
	if err != nil {
		return nil, err
	}

	params := newExecParams(cfg)

	ctx, cancel := context.WithTimeout(ctx, params.timeout)
	defer cancel()

	start := time.Now()

	output := map[string]any{
		checkerdef.OutputKeyHost: cfg.Host,
		checkerdef.OutputKeyPort: params.port,
	}

	if cfg.Socket != "" {
		output = map[string]any{"socket": cfg.Socket}
	} else if checkerdef.Tunneled(ctx) {
		output["tunneled"] = true
	}

	conn, err := openDB(ctx, &params.pqCfg, cfg.Socket)
	if err != nil {
		return sqlcheck.OpenError(start, err), nil
	}

	defer func() { _ = conn.Close() }()

	return sqlcheck.Run(ctx, conn, params.query, start, output), nil
}
