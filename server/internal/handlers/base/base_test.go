package base_test

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"
	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/analytics/analyticstest"
	"github.com/fclairamb/solidping/server/internal/errorreport/errorreporttest"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
)

var errDatabaseExploded = errors.New("database exploded")

// errorWriteCase drives one call into the HandlerBase error funnel and says how
// many Sentry events it must produce.
type errorWriteCase struct {
	name       string
	write      func(h *base.HandlerBase, w http.ResponseWriter, r *http.Request) error
	wantStatus int
	wantEvents int
}

// TestHandlerBase_ErrorWritesReportOnly5xx pins the whole rule in one table:
// server faults are reported, client faults never are. The 4xx rows are the
// positive controls — if reporting were wired to the funnel rather than to the
// status, they would fail.
func TestHandlerBase_ErrorWritesReportOnly5xx(t *testing.T) {
	t.Parallel()

	cases := []errorWriteCase{
		{
			name: "WriteInternalError reports",
			write: func(h *base.HandlerBase, w http.ResponseWriter, r *http.Request) error {
				return h.WriteInternalError(w, r, errDatabaseExploded)
			},
			wantStatus: http.StatusInternalServerError,
			wantEvents: 1,
		},
		{
			name: "WriteErrorErr at 5xx reports",
			write: func(h *base.HandlerBase, w http.ResponseWriter, r *http.Request) error {
				return h.WriteErrorErr(w, r, http.StatusServiceUnavailable,
					base.ErrorCodeInternalError, "Upstream unavailable", errDatabaseExploded)
			},
			wantStatus: http.StatusServiceUnavailable,
			wantEvents: 1,
		},
		{
			name: "WriteErrorErr at 4xx stays silent",
			write: func(h *base.HandlerBase, w http.ResponseWriter, r *http.Request) error {
				return h.WriteErrorErr(w, r, http.StatusNotFound,
					base.ErrorCodeNotFound, "Check not found", errDatabaseExploded)
			},
			wantStatus: http.StatusNotFound,
			wantEvents: 0,
		},
		{
			name: "WriteErrorErr at 422 stays silent",
			write: func(h *base.HandlerBase, w http.ResponseWriter, r *http.Request) error {
				return h.WriteErrorErr(w, r, http.StatusUnprocessableEntity,
					base.ErrorCodeValidationError, "Invalid payload", errDatabaseExploded)
			},
			wantStatus: http.StatusUnprocessableEntity,
			wantEvents: 0,
		},
		{
			name: "WriteError stays silent",
			write: func(h *base.HandlerBase, w http.ResponseWriter, _ *http.Request) error {
				return h.WriteError(w, http.StatusForbidden, base.ErrorCodeForbidden, "Nope")
			},
			wantStatus: http.StatusForbidden,
			wantEvents: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)

			hub, transport, err := errorreporttest.NewHub(t)
			r.NoError(err)

			handlerBase := base.NewHandlerBase(nil)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/orgs/acme/checks", http.NoBody)
			req = req.WithContext(sentry.SetHubOnContext(req.Context(), hub))

			r.NoError(tc.write(&handlerBase, rec, req))
			r.Equal(tc.wantStatus, rec.Code)
			r.Equal(tc.wantEvents, transport.Len())

			if tc.wantEvents > 0 {
				r.Equal("database exploded", transport.Events()[0].Exception[0].Value)
			}
		})
	}
}

// A handler that writes a 500 outside an HTTP chain (a unit test, a non-HTTP
// caller) has no hub on its request and must not blow up or report.
func TestHandlerBase_WriteInternalErrorWithoutHubIsSafe(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	_, transport, err := errorreporttest.NewHub(t)
	r.NoError(err)

	handlerBase := base.NewHandlerBase(nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/orgs/acme/checks", http.NoBody)

	r.NoError(handlerBase.WriteInternalError(rec, req, errDatabaseExploded))
	r.Equal(http.StatusInternalServerError, rec.Code)
	r.Equal(0, transport.Len())
}

// The 500 body shape is what Recoverer reuses for a panic, so pin it here.
func TestHandlerBase_WriteInternalErrorBodyShape(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	handlerBase := base.NewHandlerBase(nil)
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/orgs/acme/checks", http.NoBody)

	r.NoError(handlerBase.WriteInternalError(rec, req, errDatabaseExploded))

	var body base.ErrorResponse

	r.NoError(json.NewDecoder(rec.Body).Decode(&body))
	r.Equal(string(base.ErrorCodeInternalError), body.Code)
	r.Equal("Internal server error", body.Title)
	r.Equal("application/json", rec.Header().Get("Content-Type"))
}

//nolint:paralleltest // binds the process-wide analytics client
func TestHandlerBase_5xxReachesPostHogWithSessionID(t *testing.T) {
	handlerBase := base.NewHandlerBase(nil)

	cases := []struct {
		name string
		call func(w http.ResponseWriter, r *http.Request) error
		want int
	}{
		{"internal error", func(w http.ResponseWriter, r *http.Request) error {
			return handlerBase.WriteInternalError(w, r, errDatabaseExploded)
		}, 1},
		{"503", func(w http.ResponseWriter, r *http.Request) error {
			return handlerBase.WriteErrorErr(w, r, http.StatusServiceUnavailable,
				base.ErrorCodeInternalError, "down", errDatabaseExploded)
		}, 1},
		{"404", func(w http.ResponseWriter, r *http.Request) error {
			return handlerBase.WriteErrorErr(w, r, http.StatusNotFound,
				base.ErrorCodeNotFound, "nope", errDatabaseExploded)
		}, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ph := analyticstest.Install(t)
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/x", http.NoBody)
			req.Header.Set("X-Posthog-Session-Id", "sess-42")

			require.NoError(t, tc.call(httptest.NewRecorder(), req))

			excs := ph.Exceptions()
			require.Len(t, excs, tc.want)

			if tc.want > 0 {
				require.Equal(t, "sess-42", excs[0].SessionID)
			}
		})
	}
}

func TestHandlerBase_WriteInternalErrorTransientIs503(t *testing.T) {
	t.Parallel()

	_, transport, err := errorreporttest.NewHub(t)
	require.NoError(t, err)

	cases := map[string]error{
		"net timeout":    fmt.Errorf("query: %w", &net.OpError{Op: "read", Err: timeoutError{}}),
		"deadline":       fmt.Errorf("query: %w", context.DeadlineExceeded),
		"query canceled": fmt.Errorf("query: %w", pgFakeError{code: "57014"}),
		"admin shutdown": fmt.Errorf("query: %w", pgFakeError{code: "57P01"}),
		"crash shutdown": fmt.Errorf("query: %w", pgFakeError{code: "57P02"}),
		"starting up":    fmt.Errorf("query: %w", pgFakeError{code: "57P03"}),
		"refused":        fmt.Errorf("query: %w", refusedDial()),
		"bad connection": fmt.Errorf("query: %w", driver.ErrBadConn),
	}

	for name, cause := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/orgs/acme/results", http.NoBody)

			handlerBase := base.NewHandlerBase(nil)
			r.NoError(handlerBase.WriteInternalError(rec, req, cause))
			r.Equal(http.StatusServiceUnavailable, rec.Code)
			r.NotEmpty(rec.Header().Get("Retry-After"))

			var body base.ErrorResponse

			r.NoError(json.NewDecoder(rec.Body).Decode(&body))
			r.Equal("SERVICE_BUSY", body.Code)
			r.Empty(body.Detail, "the error text can hold the address of the database")
			r.Equal(0, transport.Len())
		})
	}
}

func TestIsTransientDBError(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	r.False(base.IsTransientDBError(nil))
	r.False(base.IsTransientDBError(errDatabaseExploded))
	r.False(base.IsTransientDBError(pgFakeError{code: "23505"}))
	r.True(base.IsTransientDBError(context.DeadlineExceeded))
	r.True(base.IsTransientDBError(&net.OpError{Op: "read", Err: timeoutError{}}))
	r.False(base.IsTransientDBError(&net.OpError{Op: "read", Err: errDatabaseExploded}))
}

func TestTransientDBErrorKind(t *testing.T) {
	t.Parallel()

	r := require.New(t)
	r.Empty(base.TransientDBErrorKind(nil))
	r.Empty(base.TransientDBErrorKind(errDatabaseExploded))
	r.Empty(base.TransientDBErrorKind(pgFakeError{code: "23505"}))
	r.Equal(base.TransientKindDeadline, base.TransientDBErrorKind(context.DeadlineExceeded))
	r.Equal(base.TransientKindNetTimeout,
		base.TransientDBErrorKind(&net.OpError{Op: "read", Err: timeoutError{}}))
	r.Equal(base.TransientKindQueryCanceled, base.TransientDBErrorKind(pgFakeError{code: "57014"}))

	for _, code := range []string{"57P01", "57P02", "57P03"} {
		r.Equal(base.TransientKindRestarting, base.TransientDBErrorKind(pgFakeError{code: code}), code)
	}

	// 57P04 is database_dropped: no retry brings it back.
	r.Empty(base.TransientDBErrorKind(pgFakeError{code: "57P04"}))

	r.Equal(base.TransientKindBadConn, base.TransientDBErrorKind(driver.ErrBadConn))
	r.Equal(base.TransientKindConnRefused, base.TransientDBErrorKind(refusedDial()))

	// Another service refused, reached over HTTP: not the database.
	r.Empty(base.TransientDBErrorKind(&url.Error{Op: "Get", URL: "http://acme.example", Err: refusedDial()}))
}

func refusedDial() error {
	return &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
}

type timeoutError struct{}

func (timeoutError) Error() string { return "i/o timeout" }
func (timeoutError) Timeout() bool { return true }

type pgFakeError struct{ code string }

func (pgFakeError) Error() string { return "pg error" }

func (e pgFakeError) Field(k byte) string {
	if k == 'C' {
		return e.code
	}

	return ""
}

// TestHandlerBase_WriteInternalErrorOnEndedContext pins that an error which only
// echoes the end of the request's own context is neither a slow database nor a
// server fault, and that everything else keeps its answer.
func TestHandlerBase_WriteInternalErrorOnEndedContext(t *testing.T) {
	t.Parallel()

	const (
		live = iota
		expired
		// The driver's socket timer fired, the context's own one has not yet.
		pastDeadline
		canceled
	)

	netTimeout := fmt.Errorf("query: %w", &net.OpError{Op: "read", Err: timeoutError{}})
	pgCanceled := fmt.Errorf("query: %w", pgFakeError{code: "57014"})
	deadline := fmt.Errorf("query: %w", context.DeadlineExceeded)
	ctxCanceled := fmt.Errorf("query: %w", context.Canceled)
	txDone := fmt.Errorf("commit: %w", sql.ErrTxDone)

	cases := []struct {
		name       string
		ctx        int
		err        error
		wantStatus int
		wantCode   string
		wantWarn   bool
		wantEvents int
	}{
		{"expired, deadline", expired, deadline, 504, "REQUEST_TIMEOUT", false, 0},
		{"expired, socket timeout", expired, netTimeout, 504, "REQUEST_TIMEOUT", false, 0},
		{"expired, query canceled", expired, pgCanceled, 504, "REQUEST_TIMEOUT", false, 0},
		{"expired, transaction over", expired, txDone, 504, "REQUEST_TIMEOUT", false, 0},
		{"past the deadline, socket timeout", pastDeadline, netTimeout, 504, "REQUEST_TIMEOUT", false, 0},
		{"expired, unrelated error", expired, errDatabaseExploded, 500, "INTERNAL_ERROR", false, 1},
		{"canceled, context canceled", canceled, ctxCanceled, 499, "", false, 0},
		{"canceled, socket timeout", canceled, netTimeout, 499, "", false, 0},
		{"canceled, query canceled", canceled, pgCanceled, 499, "", false, 0},
		{"canceled, transaction over", canceled, txDone, 499, "", false, 0},
		{"canceled, unrelated error", canceled, errDatabaseExploded, 500, "INTERNAL_ERROR", false, 1},
		{"live, deadline", live, deadline, 503, "SERVICE_BUSY", true, 0},
		{"live, transaction over", live, txDone, 500, "INTERNAL_ERROR", false, 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			r := require.New(t)

			hub, transport, err := errorreporttest.NewHub(t)
			r.NoError(err)

			ctx, cancel := context.WithCancel(sentry.SetHubOnContext(t.Context(), hub))
			defer cancel()

			switch tc.ctx {
			case expired:
				var cancelDeadline context.CancelFunc
				ctx, cancelDeadline = context.WithDeadline(ctx, time.Now().Add(-time.Second))
				defer cancelDeadline()
			case pastDeadline:
				ctx = lateContext{ctx}
			case canceled:
				cancel()
			}

			var logs bytes.Buffer

			handlerBase := base.NewHandlerBase(nil)
			handlerBase.SetLogger(slog.New(slog.NewTextHandler(&logs, nil)))

			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/orgs/acme/results", http.NoBody)
			r.NoError(handlerBase.WriteInternalError(rec, req, tc.err))

			r.Equal(tc.wantStatus, rec.Code)
			r.Equal(tc.wantEvents, transport.Len())

			if tc.wantWarn {
				r.Contains(logs.String(), "Database unavailable or too slow, answering 503")
			} else {
				r.Empty(logs.String())
			}

			if tc.wantCode == "" {
				r.Empty(rec.Body.String())

				return
			}

			var body base.ErrorResponse

			r.NoError(json.NewDecoder(rec.Body).Decode(&body))
			r.Equal(tc.wantCode, body.Code)

			if tc.wantStatus == http.StatusGatewayTimeout {
				r.Equal(base.RequestTimeoutResponse(ctx), body, "same body as the middleware, without the error text")
			}
		})
	}
}

// lateContext is past its deadline, but its timer has not fired.
type lateContext struct{ context.Context } //nolint:containedctx // a context is what it fakes

func (lateContext) Deadline() (time.Time, bool) { return time.Now().Add(-time.Millisecond), true }

func TestRequestTimeoutResponse_Detail(t *testing.T) {
	t.Parallel()

	r := require.New(t)

	r.Equal(base.ErrorResponse{
		Title:  "Request timed out",
		Code:   "REQUEST_TIMEOUT",
		Detail: "The server took too long to produce a response",
	}, base.RequestTimeoutResponse(t.Context()))

	ctx := base.WithRequestTimeoutDetail(t.Context(), "try again")
	r.Equal("try again", base.RequestTimeoutResponse(ctx).Detail)
}
