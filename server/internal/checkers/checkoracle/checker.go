// Package checkoracle provides Oracle Database health checks.
package checkoracle

import (
	"context"
	"database/sql"
	"time"

	go_ora "github.com/sijms/go-ora/v3" // Oracle driver registration + connector API

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	checkconfig "github.com/fclairamb/solidping/server/internal/checkers/checkoracle/config"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation"
	"github.com/fclairamb/solidping/server/internal/checkers/sqlcheck"
)

// openOracle opens the Oracle handle. The check runs in a child process
// (spec 2026-12-29-02), where every connection goes through a dialer: the
// parent's, which applies the tunnel or the egress guard. go-ora hands it the
// raw host:port, so a bastion resolves the hostname.
func openOracle(ctx context.Context, connURL string) (*sql.DB, error) {
	// nil only outside of that child. The driver negotiates TLS above this
	// dialer either way.
	dialer := checkerdef.OutboundDialer(ctx)
	if dialer == nil {
		return sql.Open("oracle", connURL)
	}

	connector := go_ora.NewConnector(connURL)
	if oracleConnector, ok := connector.(*go_ora.OracleConnector); ok {
		oracleConnector.Dialer(dialer)
	}

	return sql.OpenDB(connector), nil
}

// OracleChecker implements the Checker interface for Oracle Database checks.
type OracleChecker struct{}

// Type returns the check type identifier.
func (c *OracleChecker) Type() checkerdef.CheckType {
	return checkerdef.CheckTypeOracle
}

// Validate checks if the configuration is valid. Every rule lives in the light
// `config` sub-package so an offline validator (`sp checks validate`) can run it
// without linking this checker's execution client.
func (c *OracleChecker) Validate(spec *checkerdef.CheckSpec) error {
	return checkconfig.ValidateSpec(spec)
}

type execParams struct {
	timeout time.Duration
	query   string
	port    int
	connURL string
}

func newExecParams(cfg *OracleConfig) execParams {
	params := execParams{
		timeout: cfg.Timeout,
		query:   cfg.Query,
		port:    cfg.Port,
		connURL: cfg.BuildConnURL(),
	}

	if params.timeout == 0 {
		params.timeout = defaultTimeout
	}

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
func (c *OracleChecker) Execute(ctx context.Context, config checkerdef.Config) (*checkerdef.Result, error) {
	cfg, err := checkerdef.AssertConfig[*OracleConfig](config)
	if err != nil {
		return nil, err
	}

	return isolation.Execute(ctx, c.Type(), cfg, newExecParams(cfg).timeout)
}

// execute performs the Oracle check in the child process and returns the result.
func (c *OracleChecker) execute(
	ctx context.Context,
	config checkerdef.Config,
) (*checkerdef.Result, error) {
	cfg, err := checkerdef.AssertConfig[*OracleConfig](config)
	if err != nil {
		return nil, err
	}

	params := newExecParams(cfg)

	ctx, cancel := context.WithTimeout(ctx, params.timeout)
	defer cancel()

	start := time.Now()

	output := map[string]any{
		"host": cfg.Host,
		"port": params.port,
	}

	if cfg.ServiceName != "" {
		output["service_name"] = cfg.ServiceName
	}

	if checkerdef.Tunneled(ctx) {
		output["tunneled"] = true
	}

	conn, err := openOracle(ctx, params.connURL)
	if err != nil {
		return sqlcheck.OpenError(start, err), nil
	}

	defer func() { _ = conn.Close() }()

	return sqlcheck.Run(ctx, conn, params.query, start, output), nil
}
