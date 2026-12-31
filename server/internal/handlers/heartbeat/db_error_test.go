package heartbeat_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/config"
	"github.com/fclairamb/solidping/server/internal/db"
	"github.com/fclairamb/solidping/server/internal/db/models"
	"github.com/fclairamb/solidping/server/internal/handlers/base"
	"github.com/fclairamb/solidping/server/internal/handlers/heartbeat"
	"github.com/fclairamb/solidping/server/internal/heartbeatpush"
	"github.com/fclairamb/solidping/server/internal/httpx"
	"github.com/fclairamb/solidping/server/internal/jobs/jobsvc"
	"github.com/fclairamb/solidping/server/internal/notifier"
)

var errLookupFailed = errors.New("lookup failed")

// startingUpError is what Postgres answers while it restarts.
type startingUpError struct{}

func (startingUpError) Error() string { return "FATAL: the database system is starting up" }

func (startingUpError) Field(k byte) string {
	if k == 'C' {
		return "57P03"
	}

	return ""
}

// failingLookups fails the lookups of a beat's target.
type failingLookups struct {
	db.Service
	orgErr   error
	checkErr error
}

func (f *failingLookups) GetOrganizationBySlug(ctx context.Context, slug string) (*models.Organization, error) {
	if f.orgErr != nil {
		return nil, f.orgErr
	}

	return f.Service.GetOrganizationBySlug(ctx, slug)
}

//nolint:revive // the name comes from db.Service
func (f *failingLookups) GetCheckByUidOrSlug(ctx context.Context, orgUID, identifier string) (*models.Check, error) {
	if f.checkErr != nil {
		return nil, f.checkErr
	}

	return f.Service.GetCheckByUidOrSlug(ctx, orgUID, identifier)
}

// TestHeartbeatLookupFailureIsNotNotFound pins that a database error on either
// lookup is never answered as an unknown organization or check: a sender that
// only retries on 5xx would drop the ping.
func TestHeartbeatLookupFailureIsNotNotFound(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		orgErr     error
		checkErr   error
		wantStatus int
		wantCode   base.ErrorCode
	}{
		{"no failure", nil, nil, http.StatusOK, ""},
		{"organization, generic", errLookupFailed, nil, http.StatusInternalServerError, base.ErrorCodeInternalError},
		{"check, generic", nil, errLookupFailed, http.StatusInternalServerError, base.ErrorCodeInternalError},
		{"organization, restart", startingUpError{}, nil, http.StatusServiceUnavailable, base.ErrorCodeServiceBusy},
		{"check, restart", nil, startingUpError{}, http.StatusServiceUnavailable, base.ErrorCodeServiceBusy},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := require.New(t)

			s := newHeartbeatHandlerSetup(t)
			dbSvc := &failingLookups{Service: s.dbSvc, orgErr: tc.orgErr, checkErr: tc.checkErr}
			jobs := jobsvc.NewService(s.dbSvc.DB(), dbSvc, notifier.NewLocalEventNotifier(), nil)
			svc := heartbeat.NewService(dbSvc, jobs, nil, nil, 0)

			router := httpx.New()
			router.GET("/api/v1/heartbeat/:org/:identifier", heartbeat.NewHandler(svc, &config.Config{}).ReceiveHeartbeat)

			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, s.url()+"?token="+testToken, http.NoBody)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			r.Equal(tc.wantStatus, rec.Code, rec.Body.String())
			r.Equal(tc.wantStatus == http.StatusServiceUnavailable, rec.Header().Get("Retry-After") != "")

			var body base.ErrorResponse
			r.NoError(json.NewDecoder(rec.Body).Decode(&body))
			r.Equal(string(tc.wantCode), body.Code)

			// The TCP and UDP transports report the same failure as a fault, not
			// as a rejected beat.
			beat, err := heartbeatpush.ParseLine([]byte(sp1(s.org.Slug, s.check.UID, testToken, "")))
			r.NoError(err)

			accepted, err := svc.HandleBeat(t.Context(), beat, "192.0.2.1", heartbeatpush.TransportTCP)
			r.Equal(tc.wantStatus == http.StatusOK, accepted)

			if tc.wantStatus == http.StatusOK {
				r.NoError(err)
			} else {
				r.Error(err)
			}
		})
	}
}

// TestHeartbeatUnknownTargetStaysNotFound is the other side: a row that is not
// there still answers 404.
func TestHeartbeatUnknownTargetStaysNotFound(t *testing.T) {
	t.Parallel()

	s := newHeartbeatHandlerSetup(t)

	for path, code := range map[string]base.ErrorCode{
		"/api/v1/heartbeat/no-such-org/" + s.check.UID:       base.ErrorCodeOrganizationNotFound,
		"/api/v1/heartbeat/" + s.org.Slug + "/no-such-check": base.ErrorCodeCheckNotFound,
	} {
		r := require.New(t)

		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path+"?token="+testToken, http.NoBody)
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, req)

		r.Equal(http.StatusNotFound, rec.Code, rec.Body.String())

		var body base.ErrorResponse
		r.NoError(json.NewDecoder(rec.Body).Decode(&body))
		r.Equal(string(code), body.Code)
	}
}
