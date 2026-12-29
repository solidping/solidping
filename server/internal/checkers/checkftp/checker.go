// Package checkftp provides FTP server availability checks.
package checkftp

import (
	"cmp"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/jlaffaye/ftp"

	"github.com/fclairamb/solidping/server/internal/checkers/checkerdef"
	checkconfig "github.com/fclairamb/solidping/server/internal/checkers/checkftp/config"
	"github.com/fclairamb/solidping/server/internal/checkers/isolation"
)

// FTPChecker implements the Checker interface for FTP checks.
type FTPChecker struct{}

// Type returns the check type identifier.
func (c *FTPChecker) Type() checkerdef.CheckType {
	return checkerdef.CheckTypeFTP
}

// Validate checks if the configuration is valid. Every rule lives in the light
// `config` sub-package so an offline validator (`sp checks validate`) can run it
// without linking this checker's execution client.
func (c *FTPChecker) Validate(spec *checkerdef.CheckSpec) error {
	return checkconfig.ValidateSpec(spec)
}

// Execute performs the check in a child process (spec 2026-12-29-02): the
// library keeps everything a server sends in a listing.
func (c *FTPChecker) Execute(ctx context.Context, config checkerdef.Config) (*checkerdef.Result, error) {
	cfg, err := checkerdef.AssertConfig[*FTPConfig](config)
	if err != nil {
		return nil, err
	}

	return isolation.Execute(ctx, c.Type(), cfg, cmp.Or(cfg.Timeout, defaultTimeout))
}

// execute performs the FTP check.
//
//nolint:funlen // FTP protocol flow requires comprehensive logic
func (c *FTPChecker) execute(ctx context.Context, config checkerdef.Config) (*checkerdef.Result, error) {
	cfg, err := checkerdef.AssertConfig[*FTPConfig](config)
	if err != nil {
		return nil, err
	}

	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}

	port := cfg.Port
	if port == 0 {
		port = defaultPort
		if cfg.TLSMode == TLSModeImplicit {
			port = implicitTLSPort
		}
	}

	username := cfg.Username
	if username == "" {
		username = defaultUsername
	}

	// The deadline of every read and write, not only of the dials.
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	metrics := map[string]any{}
	output := map[string]any{
		"host": cfg.Host,
		"port": port,
	}

	target := net.JoinHostPort(cfg.Host, strconv.Itoa(port))

	// Establish connection
	connectStart := time.Now()

	var conn *ftp.ServerConn

	// One dialer for the control connection AND every passive-mode data
	// connection, so a PASV reply naming a private address meets the egress
	// guard (spec 2026-09-25-19) too, and a tunneled transfer goes through the
	// bastion, which resolves the hostname.
	ftpConns := &connections{
		ctx: ctx, dialer: checkerdef.OutboundDialerOr(ctx, &net.Dialer{Timeout: timeout}),
	}
	dialOpts := []ftp.DialOption{ftp.DialWithDialFunc(ftpConns.dial)}

	if checkerdef.Tunneled(ctx) {
		output["tunneled"] = true
	}

	switch cfg.TLSMode {
	case TLSModeImplicit:
		tlsConfig := &tls.Config{
			ServerName:         cfg.Host,
			InsecureSkipVerify: !cfg.TLSVerify,
		}

		ftpConns.tlsConfig, ftpConns.implicitTLS = tlsConfig, true
		dialOpts = append(dialOpts, ftp.DialWithTLS(tlsConfig))
	case TLSModeExplicit:
		tlsConfig := &tls.Config{
			ServerName:         cfg.Host,
			InsecureSkipVerify: !cfg.TLSVerify,
		}

		ftpConns.tlsConfig = tlsConfig
		dialOpts = append(dialOpts, ftp.DialWithExplicitTLS(tlsConfig))
	}

	conn, err = ftp.Dial(target, dialOpts...)
	if err != nil {
		if isTimeout(ctx, err) {
			return &checkerdef.Result{
				Status:   checkerdef.StatusTimeout,
				Duration: time.Since(start),
				Output:   mergeOutput(output, map[string]any{checkerdef.OutputKeyError: "connection timeout"}),
			}, nil
		}

		return &checkerdef.Result{
			Status:   checkerdef.StatusDown,
			Duration: time.Since(start),
			Output:   mergeOutput(output, map[string]any{checkerdef.OutputKeyError: fmt.Sprintf("connection failed: %v", err)}),
		}, nil
	}

	defer func() { _ = conn.Quit() }()

	connectTime := time.Since(connectStart)
	metrics["connection_time_ms"] = float64(connectTime.Microseconds()) / microsecondsPerMs

	// Login
	authStart := time.Now()

	err = conn.Login(username, cfg.Password)
	if err != nil {
		if isTimeout(ctx, err) {
			return &checkerdef.Result{
				Status:   checkerdef.StatusTimeout,
				Duration: time.Since(start),
				Metrics:  metrics,
				Output:   mergeOutput(output, map[string]any{checkerdef.OutputKeyError: "authentication timeout"}),
			}, nil
		}

		return &checkerdef.Result{
			Status:   checkerdef.StatusDown,
			Duration: time.Since(start),
			Metrics:  metrics,
			Output:   mergeOutput(output, map[string]any{checkerdef.OutputKeyError: fmt.Sprintf("login failed: %v", err)}),
		}, nil
	}

	authTime := time.Since(authStart)
	metrics["auth_time_ms"] = float64(authTime.Microseconds()) / microsecondsPerMs

	// Verify path if specified
	if cfg.Path != "" {
		if _, err = conn.List(cfg.Path); err != nil {
			return listFailure(ctx, ftpConns, err, start, metrics, output), nil
		}
	}

	metrics["total_time_ms"] = float64(time.Since(start).Microseconds()) / microsecondsPerMs

	return &checkerdef.Result{
		Status:   checkerdef.StatusUp,
		Duration: time.Since(start),
		Metrics:  metrics,
		Output:   output,
	}, nil
}

// listFailure is the result of a listing that did not complete.
func listFailure(
	ctx context.Context, ftpConns *connections, err error, start time.Time, metrics, output map[string]any,
) *checkerdef.Result {
	status, message := checkerdef.StatusDown, fmt.Sprintf("path verification failed: %v", err)

	switch {
	case ftpConns.overLimit.Load():
		message = fmt.Sprintf("path verification failed: the listing is over the %d MiB limit", maxListingBytes>>20)
	case isTimeout(ctx, err):
		status, message = checkerdef.StatusTimeout, "path verification timeout"
	}

	return &checkerdef.Result{
		Status:   status,
		Duration: time.Since(start),
		Metrics:  metrics,
		Output:   mergeOutput(output, map[string]any{checkerdef.OutputKeyError: message}),
	}
}

func mergeOutput(base, extra map[string]any) map[string]any {
	result := make(map[string]any, len(base)+len(extra))
	for k, v := range base {
		result[k] = v
	}

	for k, v := range extra {
		result[k] = v
	}

	return result
}
