// Package checkmssql provides Microsoft SQL Server health checks.
package checkmssql

import (
	"context"
	"database/sql"
	"net"
	"time"

	mssql "github.com/microsoft/go-mssqldb" // MSSQL driver registration + connector API

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	checkconfig "github.com/fclairamb/solidping/server/internal/checkers/checkmssql/config"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation"
	"github.com/fclairamb/solidping/server/internal/checkers/sqlcheck"
)

// mssqlTunnelDialer adapts a checkerdef.ContextDialer to go-mssqldb's HostDialer.
// Implementing HostDialer (not just Dialer) is what makes the driver SKIP its own
// local DNS resolution and dial the raw host:port through the tunnel — the
// bastion resolves the hostname (see tcpDialer.DialSqlConnection). HostName is
// required by the interface but not called on the dial path.
type mssqlTunnelDialer struct {
	host   string
	dialer checkerdef.ContextDialer
}

func (d mssqlTunnelDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return d.dialer.DialContext(ctx, network, addr)
}

func (d mssqlTunnelDialer) HostName() string { return d.host }

// openMSSQL opens the SQL Server handle. The check runs in a child process
// (spec 2026-12-29-02), where every connection goes through a dialer: the
// parent's, which applies the tunnel or the egress guard.
func openMSSQL(ctx context.Context, connURL, host string) (*sql.DB, error) {
	// nil only outside of that child. The driver negotiates TLS above this
	// dialer either way.
	dialer := checkerdef.OutboundDialer(ctx)
	if dialer == nil {
		return sql.Open("sqlserver", connURL)
	}

	connector, err := mssql.NewConnector(connURL)
	if err != nil {
		return nil, err
	}

	connector.Dialer = mssqlTunnelDialer{host: host, dialer: dialer}

	return sql.OpenDB(connector), nil
}

// MSSQLChecker implements the Checker interface for Microsoft SQL Server checks.
type MSSQLChecker struct{}

// Type returns the check type identifier.
func (c *MSSQLChecker) Type() checkerdef.CheckType {
	return checkerdef.CheckTypeMSSQL
}

// Validate checks if the configuration is valid. Every rule lives in the light
// `config` sub-package so an offline validator (`sp checks validate`) can run it
// without linking this checker's execution client.
func (c *MSSQLChecker) Validate(spec *checkerdef.CheckSpec) error {
	return checkconfig.ValidateSpec(spec)
}

type execParams struct {
	timeout time.Duration
	query   string
	port    int
	connURL string
}

func newExecParams(cfg *MSSQLConfig) execParams {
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
func (c *MSSQLChecker) Execute(ctx context.Context, config checkerdef.Config) (*checkerdef.Result, error) {
	cfg, err := checkerdef.AssertConfig[*MSSQLConfig](config)
	if err != nil {
		return nil, err
	}

	return isolation.Execute(ctx, c.Type(), cfg, newExecParams(cfg).timeout)
}

// execute performs the MSSQL check in the child process and returns the result.
func (c *MSSQLChecker) execute(
	ctx context.Context,
	config checkerdef.Config,
) (*checkerdef.Result, error) {
	cfg, err := checkerdef.AssertConfig[*MSSQLConfig](config)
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

	if checkerdef.Tunneled(ctx) {
		output["tunneled"] = true
	}

	conn, err := openMSSQL(ctx, params.connURL, cfg.Host)
	if err != nil {
		return sqlcheck.OpenError(start, err), nil
	}

	defer func() { _ = conn.Close() }()

	return sqlcheck.Run(ctx, conn, params.query, start, output), nil
}
