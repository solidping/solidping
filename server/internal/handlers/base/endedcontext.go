package base

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"
)

// StatusClientClosedRequest is nginx's status for a client that closed the
// connection before the answer. Nobody receives it: it only keeps the access
// log and the metrics from counting the request as a server error.
const StatusClientClosedRequest = 499

const (
	requestTimeoutTitle         = "Request timed out"
	defaultRequestTimeoutDetail = "The server took too long to produce a response"
)

// ctxKeyTimeoutDetail is the context key of WithRequestTimeoutDetail.
type ctxKeyTimeoutDetail struct{}

// WithRequestTimeoutDetail replaces the detail of the 504 a request gets when it
// runs out of time.
func WithRequestTimeoutDetail(ctx context.Context, detail string) context.Context {
	return context.WithValue(ctx, ctxKeyTimeoutDetail{}, detail)
}

// RequestTimeoutResponse is the body of the 504 of a request that ran out of
// time. The timeout middleware and the handler share it: either may be the one
// that answers, and the client must not see which.
func RequestTimeoutResponse(ctx context.Context) ErrorResponse {
	detail, ok := ctx.Value(ctxKeyTimeoutDetail{}).(string)
	if !ok {
		detail = defaultRequestTimeoutDetail
	}

	return ErrorResponse{
		Title:  requestTimeoutTitle,
		Code:   string(ErrorCodeRequestTimeout),
		Detail: detail,
	}
}

// ContextEnd returns why the context of a request has ended, nil while it is
// live. A deadline that has passed counts even if ctx.Err() does not say so yet:
// the database driver puts the same deadline on its socket, and that timer can
// fire just before the one of the context.
func ContextEnd(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}

	return nil
}

// EndedContextStatus returns the status of a request whose context has ended,
// when err is only the echo of that end: 504 for an expired budget,
// StatusClientClosedRequest for a client that is gone. It returns 0 when the
// context is live, and for an unrelated error, which stays a server fault.
//
// The echo is a transient error (the end of the context interrupts the
// statement or its socket), context.Canceled, or sql.ErrTxDone: database/sql
// rolls a transaction back as soon as its context ends.
func EndedContextStatus(ctx context.Context, err error) int {
	ctxErr := ContextEnd(ctx)
	if ctxErr == nil {
		return 0
	}

	if !IsTransientDBError(err) && !errors.Is(err, context.Canceled) && !errors.Is(err, sql.ErrTxDone) {
		return 0
	}

	if errors.Is(ctxErr, context.DeadlineExceeded) {
		return http.StatusGatewayTimeout
	}

	return StatusClientClosedRequest
}
