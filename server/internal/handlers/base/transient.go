package base

import (
	"context"
	"database/sql/driver"
	"errors"
	"net"
	"net/url"
	"syscall"
)

// transientRetryAfterSeconds is the Retry-After hint sent with a 503.
const transientRetryAfterSeconds = 5

// SQLSTATEs of the PostgreSQL "operator intervention" class that are worth
// retrying.
const (
	pgQueryCanceled    = "57014" // statement_timeout or a cancel request
	pgAdminShutdown    = "57P01" // the server is terminating the connection
	pgCrashShutdown    = "57P02" // another server process crashed
	pgCannotConnectNow = "57P03" // the server is shutting down or starting up
)

// Kinds of transient database error, as logged when answering 503. The log
// carries one of these fixed strings rather than the error itself: the error
// text can echo request data (a password field among them), which must never
// reach the logs.
const (
	TransientKindDeadline      = "deadline_exceeded"
	TransientKindNetTimeout    = "network_timeout"
	TransientKindQueryCanceled = "query_canceled"
	TransientKindRestarting    = "database_restarting"
	TransientKindConnRefused   = "connection_refused"
	TransientKindBadConn       = "bad_connection"
)

// TransientDBErrorKind classifies err as a transient database error and returns
// one of the TransientKind* constants, or "" when err is not transient.
func TransientDBErrorKind(err error) string {
	if err == nil {
		return ""
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return TransientKindDeadline
	}

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return TransientKindNetTimeout
	}

	// pgdriver.Error satisfies this; matching on the method keeps it testable.
	var pgErr interface{ Field(k byte) string }
	if errors.As(err, &pgErr) {
		switch pgErr.Field('C') {
		case pgQueryCanceled:
			return TransientKindQueryCanceled
		case pgAdminShutdown, pgCrashShutdown, pgCannotConnectNow:
			return TransientKindRestarting
		}
	}

	if errors.Is(err, driver.ErrBadConn) {
		return TransientKindBadConn
	}

	if isDBConnRefused(err) {
		return TransientKindConnRefused
	}

	return ""
}

// isDBConnRefused reports whether err is a refused connection to the database.
// A *url.Error comes from an HTTP client: it was another service that refused,
// which says nothing about the database.
func isDBConnRefused(err error) bool {
	var urlErr *url.Error

	return errors.Is(err, syscall.ECONNREFUSED) && !errors.As(err, &urlErr)
}

// IsTransientDBError reports whether err is a slow or restarting database, worth
// retrying, rather than a server bug. See TransientDBErrorKind.
func IsTransientDBError(err error) bool {
	return TransientDBErrorKind(err) != ""
}
